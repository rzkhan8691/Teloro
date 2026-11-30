import { FormEvent, useState } from "react";
import { Customer, DeliveryRow, Integration2, ago, atLeast, del, isPlatform, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill } from "../components/ui";
import { useSession } from "../session";

function Health({ i }: { i: Integration2 }) {
  const s = i.stats;
  if (!i.enabled) return <Pill tone="muted">paused</Pill>;
  if (s.dead) return <Pill tone="bad">{s.dead} undeliverable</Pill>;
  if (s.pending > 20 || (s.lastErrorAt && (!s.lastOk || s.lastErrorAt > s.lastOk))) return <Pill tone="warn">retrying</Pill>;
  return <Pill tone="good">healthy</Pill>;
}

function Deliveries({ id }: { id: string }) {
  const { data } = usePoll<DeliveryRow[]>(`/api/integrations/${id}/deliveries`, 4000);
  if (!data) return null;
  if (data.length === 0) return <Empty>Nothing sent yet.</Empty>;
  return (
    <table className="table compact">
      <thead><tr><th>#</th><th>Event</th><th>Status</th><th className="num">Attempts</th><th>Result</th><th>Queued</th></tr></thead>
      <tbody>
        {data.map((d) => (
          <tr key={d.id}>
            <td className="mono">{d.id}</td>
            <td>{d.event}</td>
            <td><Pill tone={d.status === "done" ? "good" : d.status === "dead" ? "bad" : "warn"}>{d.status === "done" ? "delivered" : d.status}</Pill></td>
            <td className="num">{d.attempts}</td>
            <td className="small">{d.lastCode ? `HTTP ${d.lastCode}` : ""} {d.lastError}{d.status === "pending" && d.attempts > 0 ? ` · next try ${ago(d.nextAt).replace(" ago", "")}` : ""}</td>
            <td>{ago(d.createdAt)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

const blank = { kind: "webhook" as Integration2["kind"], name: "", url: "", events: "alert.*,device.offline", org: "", bucket: "", token: "", customer: "" };

export default function Integrations() {
  const { me } = useSession();
  const { data, error, refresh } = usePoll<Integration2[]>("/api/integrations", 4000);
  const { data: customers } = usePoll<Customer[]>(isPlatform(me) ? "/api/customers" : null, 60000);
  const [open, setOpen] = useState<string | null>(null);
  const [form, setForm] = useState(blank);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [secret, setSecret] = useState<{ name: string; value: string } | null>(null);
  const admin = atLeast(me, "admin"), operator = atLeast(me, "operator");

  const act = (p: Promise<unknown>, ok?: string) =>
    p.then(() => { if (ok) setMsg({ ok: true, text: ok }); refresh(); }).catch((e) => setMsg({ ok: false, text: e.message }));

  const create = async (e: FormEvent) => {
    e.preventDefault();
    try {
      const r = await post<{ integration: Integration2; signingSecret: string }>("/api/integrations", form);
      setMsg({ ok: true, text: `${r.integration.name} added` });
      if (r.signingSecret) setSecret({ name: r.integration.name, value: r.signingSecret });
      setForm(blank);
      refresh();
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  return (
    <>
      <PageHeader title="Integrations" sub="Send events to your systems by signed webhook, and stream every reading to your own InfluxDB. Deliveries are queued and retried, so nothing is lost while your side is down." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}
      {secret && (
        <div className="ok-note secret">
          Signing secret for <b>{secret.name}</b> (shown once; store it now): <code>{secret.value}</code>
          <div className="small">Verify each request: HMAC-SHA256 of <code>timestamp + "." + body</code> with this secret must equal the <code>X-Teloro-Signature</code> header.</div>
          <button className="linkbtn" onClick={() => setSecret(null)}>Done</button>
        </div>
      )}

      <Card title="Destinations">
        {data && data.length === 0 ? <Empty>No integrations yet.</Empty> : (data ?? []).map((i) => (
          <div key={i.id} className="integration">
            <div className="row-between">
              <div>
                <Pill tone="info">{i.kind === "influxdb" ? "InfluxDB" : "Webhook"}</Pill> <b>{i.name}</b>
                <span className="muted small"> · {i.url}{i.kind === "influxdb" ? ` · org ${i.org} · bucket ${i.bucket}` : ` · events ${i.events}`}
                  {isPlatform(me) && ` · ${i.customer || "all customers"}`}</span>
              </div>
              <div className="row-gap">
                <Health i={i} />
                {operator && <button className="btn" onClick={() => act(post(`/api/integrations/${i.id}/test`), "Test delivery queued")}>Send test</button>}
                {admin && i.stats.dead > 0 && <button className="btn" onClick={() => act(post(`/api/integrations/${i.id}/retry`), "Undeliverable items queued again")}>Retry failed</button>}
                {admin && <button className="btn" onClick={() => act(post(`/api/integrations/${i.id}/${i.enabled ? "disable" : "enable"}`))}>{i.enabled ? "Pause" : "Resume"}</button>}
                {admin && <button className="btn danger" onClick={() => window.confirm(`Delete ${i.name}? Queued deliveries are dropped.`) && act(del(`/api/integrations/${i.id}`), `${i.name} deleted`)}>Delete</button>}
                <button className="btn" onClick={() => setOpen(open === i.id ? null : i.id)}>{open === i.id ? "Hide log" : "Delivery log"}</button>
              </div>
            </div>
            <div className="int-stats">
              <span><b>{i.stats.delivered24h}</b> delivered in 24 h</span>
              <span><b>{i.stats.pending}</b> queued</span>
              <span>{i.stats.lastOk ? `last success ${ago(i.stats.lastOk)}` : "no successful delivery yet"}</span>
              {i.stats.lastError && <span className="bad-text">last error: {i.stats.lastError}</span>}
            </div>
            {open === i.id && <Deliveries id={i.id} />}
          </div>
        ))}
      </Card>

      {admin && (
        <Card title="Add a destination">
          <form className="form" onSubmit={create}>
            <div className="form-row">
              <label>Type
                <select value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value as Integration2["kind"] })}>
                  <option value="webhook">Webhook (events)</option>
                  <option value="influxdb">InfluxDB (all readings)</option>
                </select>
              </label>
              <label>Name<input required placeholder={form.kind === "webhook" ? "Ops alerts" : "Plant historian"} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></label>
              {isPlatform(me) && (
                <label>Customer
                  <select value={form.customer} onChange={(e) => setForm({ ...form, customer: e.target.value })}>
                    <option value="">All customers</option>
                    {(customers ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </select>
                </label>
              )}
            </div>
            <label>{form.kind === "webhook" ? "Endpoint URL" : "InfluxDB URL"}
              <input required type="url" placeholder={form.kind === "webhook" ? "https://example.com/teloro" : "https://influx.example.com:8086"} value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} />
            </label>
            {form.kind === "webhook" ? (
              <label>Events (comma separated, * wildcard)
                <input value={form.events} onChange={(e) => setForm({ ...form, events: e.target.value })} />
                <span className="muted small">For example <code>alert.*</code>, <code>device.offline</code>, <code>ota.*</code>, or <code>*</code> for everything.</span>
              </label>
            ) : (
              <div className="form-row">
                <label>Organization<input required value={form.org} onChange={(e) => setForm({ ...form, org: e.target.value })} /></label>
                <label>Bucket<input required value={form.bucket} onChange={(e) => setForm({ ...form, bucket: e.target.value })} /></label>
                <label>API token (write access)<input required type="password" value={form.token} onChange={(e) => setForm({ ...form, token: e.target.value })} /></label>
              </div>
            )}
            {form.kind === "influxdb" && <p className="muted small">Each reading is written as <code>teloro,device=&lt;id&gt;,variable=&lt;name&gt; value=&lt;value&gt;</code> with its original timestamp.</p>}
            <button className="btn primary" type="submit">Add {form.kind === "webhook" ? "webhook" : "InfluxDB link"}</button>
          </form>
        </Card>
      )}
    </>
  );
}
