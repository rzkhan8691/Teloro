import { FormEvent, useState } from "react";
import { Billing, Customer, Invoice, Subscription, fmtDate, isPlatform, money, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill, Stat } from "../components/ui";
import { useSession } from "../session";

const lastDay = (end: string) => new Date(new Date(end).getTime() - 86400000).toISOString();
const invTone = { draft: "muted", issued: "warn", paid: "good", void: "muted" } as const;

function InvoiceRow({ inv, platform, onChange, onError }: { inv: Invoice; platform: boolean; onChange: () => void; onError: (m: string) => void }) {
  const [open, setOpen] = useState(false);
  const act = (a: string) => post(`/api/invoices/${inv.id}/${a}`).then(onChange).catch((e) => onError(e.message));
  return (
    <>
      <tr>
        <td><button className="linkbtn" onClick={() => setOpen(!open)}>{inv.number}</button></td>
        {platform && <td>{inv.customer}</td>}
        <td>{fmtDate(inv.periodStart)} – {fmtDate(lastDay(inv.periodEnd))}</td>
        <td className="num"><b>{money(inv.totalCents, inv.currency)}</b></td>
        <td><Pill tone={invTone[inv.status]}>{inv.status}</Pill>{inv.status === "issued" && inv.dueAt && <div className="muted small">due {fmtDate(inv.dueAt)}</div>}</td>
        <td className="num">
          {platform && (
            <div className="row-gap end">
              {inv.status === "draft" && <button className="btn primary" onClick={() => act("issue")}>Issue</button>}
              {inv.status === "issued" && <button className="btn" onClick={() => act("paid")}>Mark paid</button>}
              {(inv.status === "draft" || inv.status === "issued") && <button className="btn danger" onClick={() => window.confirm(`Void ${inv.number}?`) && act("void")}>Void</button>}
            </div>
          )}
        </td>
      </tr>
      {open && (
        <tr className="detail-row">
          <td colSpan={platform ? 6 : 5}>
            <table className="table compact">
              <thead><tr><th>Item</th><th className="num">Qty</th><th className="num">Unit</th><th className="num">Amount</th></tr></thead>
              <tbody>
                {inv.lines.map((l, i) => <tr key={i}><td>{l.description}</td><td className="num">{l.quantity}</td><td className="num">{money(l.unitCents, inv.currency)}</td><td className="num">{money(l.amountCents, inv.currency)}</td></tr>)}
                <tr><td colSpan={3}><b>Total</b></td><td className="num"><b>{money(inv.totalCents, inv.currency)}</b></td></tr>
              </tbody>
            </table>
          </td>
        </tr>
      )}
    </>
  );
}

function SubCard({ s, plans }: { s: Subscription; plans: Billing["plans"] }) {
  const plan = plans.find((p) => p.id === s.plan);
  return (
    <div className="stats">
      <Stat label="Plan" value={plan?.name ?? s.plan} sub={plan?.features} />
      <Stat label="Current term" value={`${fmtDate(s.periodStart)}`} sub={`renews ${fmtDate(s.periodEnd)}`} />
      <Stat label="Billable devices" value={s.activeDevices} sub={`${money(s.deviceYearCents, s.currency)} per device per year`} />
      <Stat label="New activations this term" value={s.newActivations} sub={`${money(s.activationCents, s.currency)} each, prepaid 5 years`} />
      <Stat label="This term (estimate)" value={money(s.estimateCents, s.currency)} />
    </div>
  );
}

export default function BillingPage() {
  const { me } = useSession();
  const platform = isPlatform(me);
  const { data, error, refresh } = usePoll<Billing>("/api/billing", 15000);
  const { data: customers } = usePoll<Customer[]>(platform ? "/api/customers" : null, 60000);
  const [form, setForm] = useState({ customer: "", plan: "professional", deviceYear: "", activation: "" });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const fail = (t: string) => setMsg({ ok: false, text: t });

  const subscribe = (e: FormEvent) => {
    e.preventDefault();
    post(`/api/billing/${form.customer}/subscription`, {
      plan: form.plan,
      deviceYearCents: form.deviceYear ? Math.round(+form.deviceYear * 100) : 0,
      activationCents: form.activation ? Math.round(+form.activation * 100) : 0,
    }).then(() => { setMsg({ ok: true, text: `Subscription saved for ${form.customer}` }); refresh(); }).catch((err) => fail(err.message));
  };
  const generate = (customer: string) =>
    post<Invoice>(`/api/billing/${customer}/invoices`).then((inv) => { setMsg({ ok: true, text: `Draft ${inv.number} created: ${money(inv.totalCents, inv.currency)}` }); refresh(); }).catch((err) => fail(err.message));

  return (
    <>
      <PageHeader title="Billing" sub="A prepaid 5-year activation per device, plus a yearly platform subscription per active device." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}

      {!platform && (data?.subscription ? <SubCard s={data.subscription} plans={data.plans} /> : data && <Card><Empty>No subscription is set up yet. Contact Teloro to choose a plan.</Empty></Card>)}

      {platform && (
        <Card title="Subscriptions">
          {(data?.subscriptions ?? []).length === 0 ? <Empty>No subscriptions yet.</Empty> : (
            <table className="table">
              <thead><tr><th>Customer</th><th>Plan</th><th>Term</th><th className="num">Billable devices</th><th className="num">New activations</th><th className="num">Per device / year</th><th className="num">Estimate</th><th></th></tr></thead>
              <tbody>
                {data!.subscriptions!.map((s) => (
                  <tr key={s.customer}>
                    <td><b>{customers?.find((c) => c.id === s.customer)?.name ?? s.customer}</b></td>
                    <td>{s.plan}</td>
                    <td>{fmtDate(s.periodStart)} – {fmtDate(lastDay(s.periodEnd))}</td>
                    <td className="num">{s.activeDevices}</td>
                    <td className="num">{s.newActivations}</td>
                    <td className="num">{money(s.deviceYearCents, s.currency)}</td>
                    <td className="num"><b>{money(s.estimateCents, s.currency)}</b></td>
                    <td className="num"><button className="btn" onClick={() => generate(s.customer)}>Create invoice</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Card>
      )}

      <Card title="Invoices">
        {data && data.invoices.length === 0 ? <Empty>No invoices yet.</Empty> : (
          <table className="table">
            <thead><tr><th>Number</th>{platform && <th>Customer</th>}<th>Term</th><th className="num">Total</th><th>Status</th><th></th></tr></thead>
            <tbody>{(data?.invoices ?? []).map((inv) => <InvoiceRow key={inv.id} inv={inv} platform={platform} onChange={refresh} onError={fail} />)}</tbody>
          </table>
        )}
      </Card>

      <div className="grid-2">
        <Card title="Plans">
          <table className="table">
            <thead><tr><th>Plan</th><th className="num">Per device / year</th><th className="num">Activation (5 years)</th><th>Includes</th></tr></thead>
            <tbody>{(data?.plans ?? []).map((p) => <tr key={p.id}><td><b>{p.name}</b></td><td className="num">{money(p.deviceYearCents)}</td><td className="num">{money(p.activationCents)}</td><td className="small">{p.features}</td></tr>)}</tbody>
          </table>
          <p className="muted small">List prices are placeholders; set your own per customer.</p>
        </Card>
        {platform && (
          <Card title="Set a subscription">
            <form className="form" onSubmit={subscribe}>
              <div className="form-row">
                <label>Customer
                  <select required value={form.customer} onChange={(e) => setForm({ ...form, customer: e.target.value })}>
                    <option value="">Choose…</option>
                    {(customers ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </select>
                </label>
                <label>Plan
                  <select value={form.plan} onChange={(e) => setForm({ ...form, plan: e.target.value })}>
                    {(data?.plans ?? []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
                  </select>
                </label>
              </div>
              <div className="form-row">
                <label>Custom price per device / year<input type="number" min={0} step="0.01" placeholder="list price" value={form.deviceYear} onChange={(e) => setForm({ ...form, deviceYear: e.target.value })} /></label>
                <label>Custom activation price<input type="number" min={0} step="0.01" placeholder="list price" value={form.activation} onChange={(e) => setForm({ ...form, activation: e.target.value })} /></label>
              </div>
              <button className="btn primary" type="submit">Save subscription</button>
            </form>
          </Card>
        )}
      </div>
    </>
  );
}
