import { FormEvent, useState } from "react";
import { Billing, Customer, fmtDate, money, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill } from "../components/ui";

export default function Customers() {
  const { data, error, refresh } = usePoll<Customer[]>("/api/customers", 15000);
  const { data: billing } = usePoll<Billing>("/api/billing", 30000);
  const [form, setForm] = useState({ id: "", name: "", contact: "", plan: "professional" });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const subOf = (id: string) => billing?.subscriptions?.find((s) => s.customer === id);

  const create = (e: FormEvent) => {
    e.preventDefault();
    post("/api/customers", form)
      .then(() => { setMsg({ ok: true, text: `${form.name} created. Add their first admin under Users & roles.` }); setForm({ id: "", name: "", contact: "", plan: "professional" }); refresh(); })
      .catch((err) => setMsg({ ok: false, text: err.message }));
  };
  const toggle = (c: Customer) => {
    const action = c.status === "active" ? "suspend" : "activate";
    if (action === "suspend" && !window.confirm(`Suspend ${c.name}? Their users are signed out and cannot sign in. Devices keep reporting and no data is lost.`)) return;
    post(`/api/customers/${c.id}/${action}`).then(refresh).catch((err) => setMsg({ ok: false, text: err.message }));
  };

  return (
    <>
      <PageHeader title="Customers" sub="Each customer sees only its own devices, data, alerts and integrations." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}
      <Card title="Accounts">
        {data && data.length === 0 ? <Empty>No customers yet.</Empty> : (
          <table className="table">
            <thead><tr><th>Customer</th><th>ID</th><th>Contact</th><th>Plan</th><th className="num">Devices</th><th className="num">Users</th><th className="num">This year (est.)</th><th>Since</th><th>Status</th><th></th></tr></thead>
            <tbody>
              {(data ?? []).map((c) => {
                const s = subOf(c.id);
                return (
                  <tr key={c.id}>
                    <td><b>{c.name}</b></td>
                    <td><code>{c.id}</code></td>
                    <td>{c.contact || "–"}</td>
                    <td>{s ? s.plan : <span className="muted">none</span>}</td>
                    <td className="num">{c.devices}</td>
                    <td className="num">{c.users}</td>
                    <td className="num">{s ? money(s.estimateCents, s.currency) : "–"}</td>
                    <td>{fmtDate(c.createdAt)}</td>
                    <td><Pill tone={c.status === "active" ? "good" : "bad"}>{c.status}</Pill></td>
                    <td className="num"><button className="btn" onClick={() => toggle(c)}>{c.status === "active" ? "Suspend" : "Reactivate"}</button></td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </Card>
      <Card title="New customer">
        <form className="form" onSubmit={create}>
          <div className="form-row">
            <label>Company name<input required value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value, id: form.id || "" })} /></label>
            <label>Customer ID
              <input required pattern="[a-z0-9][a-z0-9-]{1,39}" placeholder="acme-water" value={form.id} onChange={(e) => setForm({ ...form, id: e.target.value.toLowerCase() })} />
              <span className="muted small">Lowercase. Device activations for this customer carry this ID.</span>
            </label>
          </div>
          <div className="form-row">
            <label>Billing contact (email)<input type="email" value={form.contact} onChange={(e) => setForm({ ...form, contact: e.target.value })} /></label>
            <label>Plan
              <select value={form.plan} onChange={(e) => setForm({ ...form, plan: e.target.value })}>
                {(billing?.plans ?? []).map((p) => <option key={p.id} value={p.id}>{p.name} · {money(p.deviceYearCents)}/device/year</option>)}
              </select>
            </label>
          </div>
          <button className="btn primary" type="submit">Create customer</button>
        </form>
      </Card>
    </>
  );
}
