// Package console is the signed-in layer of the Teloro Console API in
// teloro-server: sign-in, role checks, per-customer data separation, and the
// database-backed pages (integrations, alerts and rules, customers and users,
// licensing, billing).
package console

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/accounts"
	"github.com/rzkhan8691/teloro/backend/internal/billing"
	"github.com/rzkhan8691/teloro/backend/internal/integrations"
	"github.com/rzkhan8691/teloro/backend/internal/licensing"
	"github.com/rzkhan8691/teloro/backend/internal/registry"
	"github.com/rzkhan8691/teloro/backend/internal/rules"
)

const cookieName = "teloro_session"

// CSRFHeader must be sent on every state-changing request. Browsers cannot
// add custom headers cross-site without a CORS preflight, which we never allow.
const CSRFHeader = "X-Teloro-Console"

type Web struct {
	Accounts     *accounts.Service
	Integrations *integrations.Service
	Rules        *rules.Engine
	Licensing    *licensing.Service
	Billing      *billing.Service
	Devices      *registry.Service
	// OnDeviceAdded and OnDeviceRemoved update the live fleet.
	OnDeviceAdded   func(registry.Added)
	OnDeviceRemoved func(id string)
	// SecureCookie marks the session cookie Secure (set behind HTTPS).
	SecureCookie bool
	// OnRulesChanged is called after rule edits (e.g. reload other instances).
	OnRulesChanged func()

	limMu    sync.Mutex
	failures map[string][]time.Time
}

type ctxKey struct{}

// UserOf returns the signed-in user of a request.
func UserOf(r *http.Request) (accounts.User, bool) {
	u, ok := r.Context().Value(ctxKey{}).(accounts.User)
	return u, ok
}

// Scope is the customer a request is limited to ("" = platform staff, all).
func Scope(r *http.Request) string {
	u, _ := UserOf(r)
	return u.Customer
}

// Actor names the user for audit entries.
func Actor(r *http.Request) string {
	u, _ := UserOf(r)
	return u.Email
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	return dec.Decode(v)
}

// requirement for a request: minimum role, and whether it is platform-only.
func requirement(method, path string) (accounts.Role, bool) {
	read := method == http.MethodGet || method == http.MethodHead
	switch {
	case strings.HasPrefix(path, "/api/customers"):
		if read {
			return accounts.Viewer, true
		}
		return accounts.Admin, true
	case strings.HasPrefix(path, "/api/firmware"), strings.HasPrefix(path, "/api/campaigns"):
		// OTA rollouts are run by the Teloro platform team for now.
		if read {
			return accounts.Viewer, true
		}
		return accounts.Operator, true
	case !read && (path == "/api/devices" || method == http.MethodDelete && strings.HasPrefix(path, "/api/devices/")):
		// Adding a device issues a billable activation; removing one revokes it.
		return accounts.Admin, false
	case path == "/api/licenses/issue":
		return accounts.Admin, true
	case strings.HasPrefix(path, "/api/billing/") && !read, strings.HasPrefix(path, "/api/invoices/"):
		return accounts.Admin, true
	case strings.HasPrefix(path, "/api/billing"), strings.HasPrefix(path, "/api/users"),
		strings.HasPrefix(path, "/api/audit"), strings.HasSuffix(path, "/revoke"):
		return accounts.Admin, false
	case strings.HasPrefix(path, "/api/integrations") && !read && !strings.HasSuffix(path, "/test"):
		return accounts.Admin, false
	case read:
		return accounts.Viewer, false
	}
	return accounts.Operator, false // functions, rules, acks, integration tests
}

// Middleware authenticates /api requests and enforces roles.
func (wb *Web) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") || p == "/api/auth/login" {
			if p == "/api/auth/login" && r.Header.Get(CSRFHeader) == "" {
				writeErr(w, http.StatusForbidden, errors.New("missing "+CSRFHeader+" header"))
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		c, err := r.Cookie(cookieName)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, errors.New("sign in required"))
			return
		}
		u, err := wb.Accounts.Session(r.Context(), c.Value)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, errors.New("session expired; sign in again"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(CSRFHeader) == "" {
			writeErr(w, http.StatusForbidden, errors.New("missing "+CSRFHeader+" header"))
			return
		}
		if p != "/api/auth/me" && p != "/api/auth/logout" && p != "/api/auth/password" {
			min, platform := requirement(r.Method, p)
			if platform && !u.Platform() {
				writeErr(w, http.StatusForbidden, errors.New("only the Teloro platform team can do this"))
				return
			}
			if !u.Role.AtLeast(min) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("your role (%s) cannot do this; %s or higher is needed", u.Role, min))
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

// Routes returns the database-backed console routes (for api.Server.Routes).
func (wb *Web) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"POST /api/auth/login":    wb.login,
		"POST /api/auth/logout":   wb.logout,
		"GET /api/auth/me":        wb.me,
		"POST /api/auth/password": wb.changePassword,

		"GET /api/integrations":                 wb.listIntegrations,
		"POST /api/integrations":                wb.createIntegration,
		"POST /api/integrations/{id}/{action}":  wb.integrationAction,
		"DELETE /api/integrations/{id}":         wb.deleteIntegration,
		"GET /api/integrations/{id}/deliveries": wb.integrationDeliveries,

		"GET /api/rules":                wb.listRules,
		"POST /api/rules":               wb.createRule,
		"POST /api/rules/{id}/{action}": wb.ruleAction,
		"DELETE /api/rules/{id}":        wb.deleteRule,
		"GET /api/alerts":               wb.listAlerts,
		"POST /api/alerts/{id}/ack":     wb.ackAlert,

		"GET /api/customers":                wb.listCustomers,
		"POST /api/customers":               wb.createCustomer,
		"POST /api/customers/{id}/{action}": wb.customerAction,
		"GET /api/users":                    wb.listUsers,
		"POST /api/users":                   wb.createUser,
		"POST /api/users/{id}":              wb.updateUser,

		"GET /api/licenses":              wb.listLicenses,
		"POST /api/devices":        wb.addDevice,
		"DELETE /api/devices/{id}": wb.removeDevice,

		"POST /api/licenses/issue":       wb.issueLicenses,
		"POST /api/licenses/{id}/revoke": wb.revokeLicense,

		"GET /api/billing":                          wb.getBilling,
		"POST /api/billing/{customer}/subscription": wb.subscribe,
		"POST /api/billing/{customer}/invoices":     wb.generateInvoice,
		"POST /api/invoices/{id}/{action}":          wb.invoiceAction,

		"GET /api/audit": wb.auditLog,
	}
}

func (wb *Web) audit(r *http.Request, action, target string) {
	u, _ := UserOf(r)
	wb.Accounts.Audit(r.Context(), u.Email, u.Customer, action, target)
}

// scopeParam: customer users always get their own customer; platform staff
// may pass ?customer= ("" = all).
func scopeParam(r *http.Request) string {
	if sc := Scope(r); sc != "" {
		return sc
	}
	return r.URL.Query().Get("customer")
}

// ---- auth ----

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (wb *Web) limited(key string) bool {
	wb.limMu.Lock()
	defer wb.limMu.Unlock()
	if wb.failures == nil {
		wb.failures = map[string][]time.Time{}
	}
	cut := time.Now().Add(-10 * time.Minute)
	var keep []time.Time
	for _, t := range wb.failures[key] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	wb.failures[key] = keep
	return len(keep) >= 5
}

func (wb *Web) fail(key string) {
	wb.limMu.Lock()
	wb.failures[key] = append(wb.failures[key], time.Now())
	wb.limMu.Unlock()
}

func (wb *Web) login(w http.ResponseWriter, r *http.Request) {
	var req struct{ Email, Password string }
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	key := clientIP(r) + "|" + strings.ToLower(req.Email)
	if wb.limited(key) {
		writeErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts; try again in 10 minutes"))
		return
	}
	tok, u, err := wb.Accounts.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if errors.Is(err, accounts.ErrBadLogin) {
			wb.fail(key)
			writeErr(w, http.StatusUnauthorized, err)
			return
		}
		writeErr(w, 500, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true, Secure: wb.SecureCookie,
		SameSite: http.SameSiteStrictMode, MaxAge: int(accounts.SessionTTL.Seconds())})
	wb.Accounts.Audit(r.Context(), u.Email, u.Customer, "auth.login", clientIP(r))
	writeJSON(w, 200, u)
}

func (wb *Web) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		wb.Accounts.Logout(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: wb.SecureCookie, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) me(w http.ResponseWriter, r *http.Request) {
	u, _ := UserOf(r)
	out := map[string]any{"user": u}
	if u.Customer != "" {
		if c, err := wb.Accounts.Customer(r.Context(), u.Customer); err == nil {
			out["customer"] = c
		}
	}
	out["canIssue"] = wb.Licensing.Key != nil && u.Platform() && u.Role == accounts.Admin
	writeJSON(w, 200, out)
}

func (wb *Web) changePassword(w http.ResponseWriter, r *http.Request) {
	u, _ := UserOf(r)
	var req struct{ Current, New string }
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if _, _, err := wb.Accounts.Login(r.Context(), u.Email, req.Current); err != nil {
		writeErr(w, 400, errors.New("current password is wrong"))
		return
	}
	if err := wb.Accounts.SetPassword(r.Context(), u.ID, req.New); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "user.password", u.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- integrations ----

func (wb *Web) listIntegrations(w http.ResponseWriter, r *http.Request) {
	list, err := wb.Integrations.List(r.Context(), scopeParam(r))
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, list)
}

func (wb *Web) createIntegration(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind, Name, Customer, URL, Events, Org, Bucket, Token string
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if sc := Scope(r); sc != "" {
		req.Customer = sc
	}
	in, secret, err := wb.Integrations.Create(r.Context(), integrations.Integration{Kind: req.Kind, Name: req.Name,
		Customer: req.Customer, URL: req.URL, Events: req.Events, Org: req.Org, Bucket: req.Bucket, Secret: req.Token,
		CreatedBy: Actor(r)})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "integration.create", in.ID+" "+in.Name)
	writeJSON(w, 201, map[string]any{"integration": in, "signingSecret": secret})
}

func (wb *Web) ownIntegration(w http.ResponseWriter, r *http.Request) (integrations.Integration, bool) {
	in, err := wb.Integrations.Get(r.Context(), r.PathValue("id"))
	if err != nil || (Scope(r) != "" && in.Customer != Scope(r)) {
		writeErr(w, 404, integrations.ErrNotFound)
		return in, false
	}
	return in, true
}

func (wb *Web) integrationAction(w http.ResponseWriter, r *http.Request) {
	in, ok := wb.ownIntegration(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var err error
	action := r.PathValue("action")
	switch action {
	case "enable", "disable":
		err = wb.Integrations.SetEnabled(ctx, in.ID, action == "enable")
	case "test":
		err = wb.Integrations.Test(ctx, in.ID)
	case "retry":
		_, err = wb.Integrations.Retry(ctx, in.ID)
	default:
		err = errors.New("action must be enable, disable, test or retry")
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "integration."+action, in.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	in, ok := wb.ownIntegration(w, r)
	if !ok {
		return
	}
	if err := wb.Integrations.Delete(r.Context(), in.ID); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "integration.delete", in.ID+" "+in.Name)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) integrationDeliveries(w http.ResponseWriter, r *http.Request) {
	in, ok := wb.ownIntegration(w, r)
	if !ok {
		return
	}
	ds, err := wb.Integrations.Deliveries(r.Context(), in.ID, 50)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, ds)
}

// ---- rules and alerts ----

func (wb *Web) listRules(w http.ResponseWriter, r *http.Request) {
	rs, err := wb.Rules.Rules(r.Context(), scopeParam(r))
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, rs)
}

func (wb *Web) rulesChanged() {
	if wb.OnRulesChanged != nil {
		wb.OnRulesChanged()
	}
}

func (wb *Web) createRule(w http.ResponseWriter, r *http.Request) {
	var rule rules.Rule
	if err := decode(r, &rule); err != nil {
		writeErr(w, 400, err)
		return
	}
	if sc := Scope(r); sc != "" {
		rule.Customer = sc
	}
	rule.CreatedBy = Actor(r)
	created, err := wb.Rules.Create(r.Context(), rule)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.rulesChanged()
	wb.audit(r, "rule.create", created.ID+" "+created.Name)
	writeJSON(w, 201, created)
}

func (wb *Web) ownRule(w http.ResponseWriter, r *http.Request) (rules.Rule, bool) {
	rule, err := wb.Rules.Get(r.Context(), r.PathValue("id"))
	if err != nil || (Scope(r) != "" && rule.Customer != Scope(r)) {
		writeErr(w, 404, rules.ErrNotFound)
		return rule, false
	}
	return rule, true
}

func (wb *Web) ruleAction(w http.ResponseWriter, r *http.Request) {
	rule, ok := wb.ownRule(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if action != "enable" && action != "disable" {
		writeErr(w, 400, errors.New("action must be enable or disable"))
		return
	}
	if err := wb.Rules.SetEnabled(r.Context(), rule.ID, action == "enable"); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.rulesChanged()
	wb.audit(r, "rule."+action, rule.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) deleteRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := wb.ownRule(w, r)
	if !ok {
		return
	}
	if err := wb.Rules.Delete(r.Context(), rule.ID); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.rulesChanged()
	wb.audit(r, "rule.delete", rule.ID+" "+rule.Name)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) listAlerts(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 1000 {
		n = 200
	}
	al, err := wb.Rules.Alerts(r.Context(), scopeParam(r), r.URL.Query().Get("state"), n)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, al)
}

func (wb *Web) ackAlert(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := wb.Rules.Alert(r.Context(), id)
	if err != nil || (Scope(r) != "" && a.Customer != Scope(r)) {
		writeErr(w, 404, rules.ErrNotFound)
		return
	}
	if err := wb.Rules.Ack(r.Context(), id, Actor(r)); err != nil {
		writeErr(w, 409, errors.New("already acknowledged"))
		return
	}
	wb.audit(r, "alert.ack", strconv.FormatInt(id, 10))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- customers and users ----

func (wb *Web) listCustomers(w http.ResponseWriter, r *http.Request) {
	cs, err := wb.Accounts.Customers(r.Context())
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, cs)
}

func (wb *Web) createCustomer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID, Name, Contact string
		Plan              string
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	c, err := wb.Accounts.CreateCustomer(r.Context(), accounts.Customer{ID: req.ID, Name: req.Name, Contact: req.Contact})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Plan != "" {
		if _, err := wb.Billing.Subscribe(r.Context(), billing.Subscription{Customer: c.ID, Plan: req.Plan}); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	wb.audit(r, "customer.create", c.ID)
	writeJSON(w, 201, c)
}

func (wb *Web) customerAction(w http.ResponseWriter, r *http.Request) {
	st := map[string]string{"suspend": "suspended", "activate": "active"}[r.PathValue("action")]
	if st == "" {
		writeErr(w, 400, errors.New("action must be suspend or activate"))
		return
	}
	if err := wb.Accounts.SetCustomerStatus(r.Context(), r.PathValue("id"), st); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "customer."+r.PathValue("action"), r.PathValue("id"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) listUsers(w http.ResponseWriter, r *http.Request) {
	c := Scope(r)
	if c == "" {
		c = r.URL.Query().Get("customer")
		if c == "" {
			c = "*"
		}
	}
	us, err := wb.Accounts.Users(r.Context(), c)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, us)
}

func (wb *Web) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email, Name, Customer, Password string
		Role                            accounts.Role
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if sc := Scope(r); sc != "" {
		req.Customer = sc
	}
	u, err := wb.Accounts.CreateUser(r.Context(), accounts.User{Email: req.Email, Name: req.Name, Role: req.Role, Customer: req.Customer}, req.Password)
	if err != nil {
		code := 400
		if errors.Is(err, accounts.ErrExists) {
			code = 409
		}
		writeErr(w, code, err)
		return
	}
	wb.audit(r, "user.create", u.Email+" as "+string(u.Role))
	writeJSON(w, 201, u)
}

func (wb *Web) updateUser(w http.ResponseWriter, r *http.Request) {
	target, err := wb.Accounts.User(r.Context(), r.PathValue("id"))
	if err != nil || (Scope(r) != "" && target.Customer != Scope(r)) {
		writeErr(w, 404, accounts.ErrNotFound)
		return
	}
	var req struct {
		Role     accounts.Role `json:"role"`
		Disabled bool          `json:"disabled"`
		Password string        `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if me, _ := UserOf(r); me.ID == target.ID && (req.Disabled || req.Role != target.Role) {
		writeErr(w, 400, errors.New("you cannot change your own role or disable yourself"))
		return
	}
	if req.Role == "" {
		req.Role = target.Role
	}
	if err := wb.Accounts.Update(r.Context(), target.ID, req.Role, req.Disabled); err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Password != "" {
		if err := wb.Accounts.SetPassword(r.Context(), target.ID, req.Password); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	wb.audit(r, "user.update", fmt.Sprintf("%s role=%s disabled=%v", target.Email, req.Role, req.Disabled))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- licensing ----

func (wb *Web) listLicenses(w http.ResponseWriter, r *http.Request) {
	list, sum, err := wb.Licensing.List(r.Context(), scopeParam(r), 5000)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"activations": list, "summary": sum})
}

func (wb *Web) issueLicenses(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Customer, Plan, Prefix string
		Count, Years           int
		Exact                  bool
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Years == 0 {
		req.Years = 5
	}
	if _, err := wb.Accounts.Customer(r.Context(), req.Customer); err != nil {
		writeErr(w, 400, fmt.Errorf("customer %q not found", req.Customer))
		return
	}
	out, err := wb.Licensing.Issue(r.Context(), req.Customer, req.Plan, req.Prefix, req.Count, req.Years, req.Exact, Actor(r))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "license.issue", fmt.Sprintf("%d for %s (%s)", len(out), req.Customer, req.Prefix))
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", `attachment; filename="activations-`+req.Customer+`.csv"`)
		cw := csv.NewWriter(w)
		cw.Write([]string{"device_id", "customer", "expires", "token"})
		for _, a := range out {
			cw.Write([]string{a.DeviceID, a.Customer, a.ExpiresAt.Format(time.RFC3339), a.Token})
		}
		cw.Flush()
		return
	}
	writeJSON(w, 201, out)
}

// ---- devices ----

func (wb *Web) addDevice(w http.ResponseWriter, r *http.Request) {
	var req registry.NewDevice
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if sc := Scope(r); sc != "" {
		req.Customer = sc // customer admins add to their own fleet only
	}
	if _, err := wb.Accounts.Customer(r.Context(), req.Customer); err != nil {
		writeErr(w, 400, fmt.Errorf("customer %q not found", req.Customer))
		return
	}
	out, err := wb.Devices.Add(r.Context(), req, Actor(r))
	if errors.Is(err, registry.ErrExists) {
		writeErr(w, 409, err)
		return
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "device.add", out.ID)
	if wb.OnDeviceAdded != nil {
		wb.OnDeviceAdded(out)
	}
	writeJSON(w, 201, out)
}

func (wb *Web) removeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	revoked, err := wb.Devices.Remove(r.Context(), id, Scope(r), Actor(r))
	if errors.Is(err, registry.ErrNotFound) {
		writeErr(w, 404, err)
		return
	}
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	wb.audit(r, "device.remove", id)
	if wb.OnDeviceRemoved != nil {
		wb.OnDeviceRemoved(id)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": len(revoked)})
}

func (wb *Web) revokeLicense(w http.ResponseWriter, r *http.Request) {
	if err := wb.Licensing.Revoke(r.Context(), r.PathValue("id"), Scope(r), Actor(r)); err != nil {
		writeErr(w, 404, err)
		return
	}
	wb.audit(r, "license.revoke", r.PathValue("id"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- billing ----

func (wb *Web) getBilling(w http.ResponseWriter, r *http.Request) {
	c := scopeParam(r)
	out := map[string]any{"plans": billing.Plans}
	if c != "" {
		sub, err := wb.Billing.Subscription(r.Context(), c)
		if err == nil {
			out["subscription"] = sub
		} else if !errors.Is(err, billing.ErrNoSubscription) {
			writeErr(w, 500, err)
			return
		}
	} else {
		// Platform view: every customer's subscription.
		cs, err := wb.Accounts.Customers(r.Context())
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		subs := []billing.Subscription{}
		for _, cu := range cs {
			if s, err := wb.Billing.Subscription(r.Context(), cu.ID); err == nil {
				subs = append(subs, s)
			}
		}
		out["subscriptions"] = subs
	}
	inv, err := wb.Billing.Invoices(r.Context(), c)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	out["invoices"] = inv
	writeJSON(w, 200, out)
}

func (wb *Web) subscribe(w http.ResponseWriter, r *http.Request) {
	var sub billing.Subscription
	if err := decode(r, &sub); err != nil {
		writeErr(w, 400, err)
		return
	}
	sub.Customer = r.PathValue("customer")
	if _, err := wb.Accounts.Customer(r.Context(), sub.Customer); err != nil {
		writeErr(w, 404, err)
		return
	}
	out, err := wb.Billing.Subscribe(r.Context(), sub)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "billing.subscription", sub.Customer+" "+sub.Plan)
	writeJSON(w, 200, out)
}

func (wb *Web) generateInvoice(w http.ResponseWriter, r *http.Request) {
	inv, err := wb.Billing.Generate(r.Context(), r.PathValue("customer"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "billing.invoice.create", inv.Number)
	writeJSON(w, 201, inv)
}

func (wb *Web) invoiceAction(w http.ResponseWriter, r *http.Request) {
	if err := wb.Billing.Transition(r.Context(), r.PathValue("id"), r.PathValue("action")); err != nil {
		writeErr(w, 400, err)
		return
	}
	wb.audit(r, "billing.invoice."+r.PathValue("action"), r.PathValue("id"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (wb *Web) auditLog(w http.ResponseWriter, r *http.Request) {
	a, err := wb.Accounts.AuditLog(r.Context(), scopeParam(r), 500)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, a)
}
