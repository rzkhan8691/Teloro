import { FormEvent, useState } from "react";
import { AuditRow, Customer, Role, User, ago, isPlatform, post, usePoll } from "../api";
import { Card, ErrorNote, PageHeader, Pill } from "../components/ui";
import { useSession } from "../session";

const roleHelp: Record<Role, string> = {
  viewer: "See devices, data, alerts and settings",
  operator: "Viewer + call device functions, manage alert rules, acknowledge alerts",
  admin: "Operator + manage users, integrations and billing",
};

function UserRow({ u, me, onChange, onError }: { u: User; me: User; onChange: () => void; onError: (m: string) => void }) {
  const self = u.id === me.id;
  const update = (role: Role, disabled: boolean) => post(`/api/users/${u.id}`, { role, disabled }).then(onChange).catch((e) => onError(e.message));
  return (
    <tr className={u.disabled ? "dim" : ""}>
      <td><b>{u.name || u.email}</b><div className="muted small">{u.email}</div></td>
      <td>
        <select value={u.role} disabled={self} onChange={(e) => update(e.target.value as Role, u.disabled)}>
          <option value="viewer">viewer</option><option value="operator">operator</option><option value="admin">admin</option>
        </select>
      </td>
      {isPlatform({ user: me, canIssue: false }) && <td>{u.customer || <Pill tone="info">Teloro</Pill>}</td>}
      <td>{u.lastLogin ? ago(u.lastLogin) : <span className="muted">never</span>}</td>
      <td>{u.disabled ? <Pill tone="muted">disabled</Pill> : <Pill tone="good">active</Pill>}</td>
      <td className="num">{!self && <button className="btn" onClick={() => update(u.role, !u.disabled)}>{u.disabled ? "Enable" : "Disable"}</button>}</td>
    </tr>
  );
}

export default function Users() {
  const { me } = useSession();
  const { data, error, refresh } = usePoll<User[]>("/api/users", 15000);
  const { data: customers } = usePoll<Customer[]>(isPlatform(me) ? "/api/customers" : null, 60000);
  const { data: audit } = usePoll<AuditRow[]>("/api/audit", 15000);
  const [form, setForm] = useState({ email: "", name: "", role: "viewer" as Role, password: "", customer: "" });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  if (!me) return null;

  const create = (e: FormEvent) => {
    e.preventDefault();
    post("/api/users", form)
      .then(() => { setMsg({ ok: true, text: `${form.email} added as ${form.role}. Share the password with them securely.` }); setForm({ ...form, email: "", name: "", password: "" }); refresh(); })
      .catch((err) => setMsg({ ok: false, text: err.message }));
  };

  return (
    <>
      <PageHeader title="Users & roles" sub={isPlatform(me) ? "Teloro staff and every customer's users." : `People who can sign in to ${me.customer?.name ?? "your account"}.`} />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}
      <div className="grid-2">
        <Card title="Users">
          <table className="table">
            <thead><tr><th>User</th><th>Role</th>{isPlatform(me) && <th>Customer</th>}<th>Last sign-in</th><th>Status</th><th></th></tr></thead>
            <tbody>
              {(data ?? []).map((u) => <UserRow key={u.id} u={u} me={me.user} onChange={refresh} onError={(t) => setMsg({ ok: false, text: t })} />)}
            </tbody>
          </table>
        </Card>
        <Card title="Add a user">
          <form className="form" onSubmit={create}>
            <div className="form-row">
              <label>Email<input required type="email" value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} /></label>
              <label>Name<input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></label>
            </div>
            {isPlatform(me) && (
              <label>Belongs to
                <select value={form.customer} onChange={(e) => setForm({ ...form, customer: e.target.value })}>
                  <option value="">Teloro platform team (sees every customer)</option>
                  {(customers ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                </select>
              </label>
            )}
            <label>Role
              <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as Role })}>
                {(["viewer", "operator", "admin"] as Role[]).map((r) => <option key={r} value={r}>{r}: {roleHelp[r]}</option>)}
              </select>
            </label>
            <label>Initial password (10+ characters)<input required minLength={10} type="password" autoComplete="new-password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></label>
            <button className="btn primary" type="submit">Add user</button>
          </form>
          <ul className="role-list">
            {(["viewer", "operator", "admin"] as Role[]).map((r) => <li key={r}><b>{r}</b> {roleHelp[r]}</li>)}
          </ul>
        </Card>
      </div>
      <Card title="Audit log">
        <table className="table compact">
          <thead><tr><th>When</th><th>Who</th>{isPlatform(me) && <th>Customer</th>}<th>Action</th><th>Target</th></tr></thead>
          <tbody>
            {(audit ?? []).slice(0, 100).map((a, i) => (
              <tr key={i}><td title={a.at}>{ago(a.at)}</td><td>{a.actor}</td>{isPlatform(me) && <td>{a.customer || "–"}</td>}<td><code>{a.action}</code></td><td>{a.target}</td></tr>
            ))}
          </tbody>
        </table>
      </Card>
    </>
  );
}
