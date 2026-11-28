package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rzkhan8691/teloro/backend/internal/accounts"
	"github.com/rzkhan8691/teloro/backend/internal/api"
	"github.com/rzkhan8691/teloro/backend/internal/billing"
	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/integrations"
	"github.com/rzkhan8691/teloro/backend/internal/licensing"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/rules"
)

type client struct {
	t      *testing.T
	srv    *httptest.Server
	cookie string
}

func (c *client) do(method, path, body string, csrf bool) (int, string) {
	req, _ := http.NewRequest(method, c.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf {
		req.Header.Set(CSRFHeader, "1")
	}
	if c.cookie != "" {
		req.Header.Set("Cookie", cookieName+"="+c.cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, ck := range resp.Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			c.cookie = ck.Value
		}
	}
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String()
}

func (c *client) login(email string) *client {
	n := &client{t: c.t, srv: c.srv}
	if code, body := n.do("POST", "/api/auth/login", `{"email":"`+email+`","password":"long-enough-pw"}`, true); code != 200 {
		c.t.Fatalf("login %s: %d %s", email, code, body)
	}
	return n
}

func TestRolesAndCustomerSeparation(t *testing.T) {
	url := os.Getenv("TELORO_TEST_DB")
	if url == "" {
		t.Skip("TELORO_TEST_DB not set")
	}
	accounts.HashIterations = 1000
	ctx := context.Background()
	db, err := pgstore.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Pool.Exec(ctx, `TRUNCATE sessions, users, customers, audit_log, integrations, deliveries, rules, alerts, activations, subscriptions, invoices CASCADE`)

	acc := &accounts.Service{Pool: db.Pool}
	acc.EnsureAdmin(ctx, "ops@teloro.io", "long-enough-pw")
	acc.CreateCustomer(ctx, accounts.Customer{ID: "acme", Name: "Acme"})
	acc.CreateCustomer(ctx, accounts.Customer{ID: "globex", Name: "Globex"})
	acc.CreateUser(ctx, accounts.User{Email: "op@acme.com", Role: accounts.Operator, Customer: "acme"}, "long-enough-pw")
	acc.CreateUser(ctx, accounts.User{Email: "view@acme.com", Role: accounts.Viewer, Customer: "acme"}, "long-enough-pw")
	acc.CreateUser(ctx, accounts.User{Email: "admin@globex.com", Role: accounts.Admin, Customer: "globex"}, "long-enough-pw")

	fl := fleet.NewStore()
	fl.PutDevice(fleet.Device{ID: "acme-1", Customer: "acme"})
	fl.PutDevice(fleet.Device{ID: "globex-1", Customer: "globex"})
	eng := rules.New(db.Pool, nil)
	eng.Load(ctx)
	web := &Web{Accounts: acc, Integrations: &integrations.Service{Pool: db.Pool}, Rules: eng,
		Licensing: &licensing.Service{Pool: db.Pool}, Billing: &billing.Service{Pool: db.Pool}}
	ui := &api.Server{Store: fl, Scope: Scope, Actor: Actor, Routes: web.Routes()}
	srv := httptest.NewServer(web.Middleware(ui.Handler()))
	defer srv.Close()
	anon := &client{t: t, srv: srv}

	if code, _ := anon.do("GET", "/api/devices", "", false); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	if code, _ := anon.do("POST", "/api/auth/login", `{"email":"op@acme.com","password":"long-enough-pw"}`, false); code != 403 {
		t.Fatal("login without CSRF header accepted")
	}
	if code, _ := anon.do("POST", "/api/auth/login", `{"email":"op@acme.com","password":"nope-nope-nope"}`, true); code != 401 {
		t.Fatal("bad password")
	}
	ops, op, viewer, globex := anon.login("ops@teloro.io"), anon.login("op@acme.com"), anon.login("view@acme.com"), anon.login("admin@globex.com")

	// Data separation: each customer sees only its devices.
	_, body := op.do("GET", "/api/devices", "", false)
	if !strings.Contains(body, "acme-1") || strings.Contains(body, "globex-1") {
		t.Fatalf("acme sees %s", body)
	}
	if code, _ := op.do("GET", "/api/devices/globex-1", "", false); code != 404 {
		t.Fatal("acme can open a globex device")
	}
	if _, body := ops.do("GET", "/api/devices", "", false); !strings.Contains(body, "globex-1") {
		t.Fatal("platform staff should see all devices")
	}

	// Roles.
	rule := `{"name":"Hot","kind":"threshold","variable":"temperature","op":">","threshold":30,"customer":"globex"}`
	if code, _ := viewer.do("POST", "/api/rules", rule, true); code != 403 {
		t.Fatal("viewer created a rule")
	}
	if code, _ := op.do("POST", "/api/rules", rule, false); code != 403 {
		t.Fatal("mutation without CSRF header accepted")
	}
	code, body := op.do("POST", "/api/rules", rule, true)
	var created rules.Rule
	json.Unmarshal([]byte(body), &created)
	if code != 201 || created.Customer != "acme" {
		t.Fatalf("operator rule: %d %s (customer must be forced to acme)", code, body)
	}
	if code, _ := globex.do("POST", "/api/rules/"+created.ID+"/disable", "", true); code != 404 {
		t.Fatal("globex changed acme's rule")
	}
	hook := `{"kind":"webhook","name":"Ops","url":"https://example.com/hook","events":"alert.*"}`
	if code, _ := op.do("POST", "/api/integrations", hook, true); code != 403 {
		t.Fatal("operator created an integration (admin only)")
	}
	if code, body := globex.do("POST", "/api/integrations", hook, true); code != 201 || !strings.Contains(body, "whsec_") {
		t.Fatalf("admin integration: %d %s", code, body)
	}
	if _, body := op.do("GET", "/api/integrations", "", false); strings.Contains(body, "Ops") {
		t.Fatal("acme sees globex integrations")
	}
	if code, _ := globex.do("POST", "/api/customers", `{"id":"evil","name":"x"}`, true); code != 403 {
		t.Fatal("customer admin created a customer")
	}
	if code, _ := op.do("POST", "/api/campaigns", `{}`, true); code != 403 {
		t.Fatal("customer started an OTA campaign")
	}
	if code, _ := globex.do("POST", "/api/users", `{"email":"x@globex.com","role":"viewer","password":"long-enough-pw","customer":"acme"}`, true); code != 201 {
		t.Fatal("globex admin could not add a user")
	}
	if _, body := globex.do("GET", "/api/users", "", false); strings.Contains(body, "acme.com") {
		t.Fatal("globex sees acme users")
	}
	if _, body := ops.do("GET", "/api/users?customer=globex", "", false); !strings.Contains(body, "x@globex.com") {
		t.Fatal("user should have been created in globex (customer forced), not acme")
	}
	// Billing: platform sets up the subscription and invoices; customer admin reads.
	if code, _ := globex.do("POST", "/api/billing/globex/subscription", `{"plan":"starter"}`, true); code != 403 {
		t.Fatal("customer set its own price")
	}
	if code, body := ops.do("POST", "/api/billing/globex/subscription", `{"plan":"starter"}`, true); code != 200 {
		t.Fatalf("subscribe %d %s", code, body)
	}
	if code, body := globex.do("GET", "/api/billing", "", false); code != 200 || !strings.Contains(body, `"plan":"starter"`) {
		t.Fatalf("billing %d %s", code, body)
	}
	if code, _ := op.do("GET", "/api/billing", "", false); code != 403 {
		t.Fatal("operator sees billing")
	}
	if code, body := ops.do("POST", "/api/licenses/issue", `{"customer":"acme","prefix":"P","count":1}`, true); code != 400 || !strings.Contains(body, "disabled") {
		t.Fatalf("issue without key: %d %s", code, body)
	}
	// Audit trail and logout.
	if _, body := globex.do("GET", "/api/audit", "", false); !strings.Contains(body, "integration.create") || strings.Contains(body, "rule.create") {
		t.Fatalf("globex audit %s", body)
	}
	op.do("POST", "/api/auth/logout", "", true)
	if code, _ := op.do("GET", "/api/devices", "", false); code != 401 {
		t.Fatal("session alive after logout")
	}
}
