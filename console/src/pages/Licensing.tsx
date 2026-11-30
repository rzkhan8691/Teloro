import { FormEvent, useMemo, useState } from "react";
import { Activation, Customer, Licenses, ago, atLeast, fmtDate, isPlatform, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill, Stat } from "../components/ui";
import { useSession } from "../session";

const tone = { active: "good", expiring: "warn", expired: "bad", revoked: "muted" } as const;

async function issueCsv(body: object) {
  const res = await fetch("/api/licenses/issue?format=csv", {
    method: "POST", credentials: "same-origin",
    headers: { "Content-Type": "application/json", "X-Teloro-Console": "1" }, body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error ?? `HTTP ${res.status}`);
  const blob = await res.blob();
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "")?.[1] ?? "activations.csv";
  a.click();
  URL.revokeObjectURL(a.href);
}

export default function Licensing() {
  const { me } = useSession();
  const { data, error, refresh } = usePoll<Licenses>("/api/licenses", 15000);
  const { data: customers } = usePoll<Customer[]>(isPlatform(me) ? "/api/customers" : null, 60000);
  const [filter, setFilter] = useState<"" | Activation["status"]>("");
  const [q, setQ] = useState("");
  const [form, setForm] = useState({ customer: "", prefix: "", count: 10, years: 5, plan: "standard" });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const rows = useMemo(() => (data?.activations ?? [])
    .filter((a) => !filter || a.status === filter)
    .filter((a) => !q || (a.deviceId + " " + a.customer).toLowerCase().includes(q.toLowerCase())), [data, filter, q]);
  const s = data?.summary;

  const revoke = (a: Activation) => {
    if (!window.confirm(`Revoke the activation of ${a.deviceId}? The device is refused at its next connection. This cannot be undone; the device would need a new activation.`)) return;
    post(`/api/licenses/${encodeURIComponent(a.tokenId)}/revoke`).then(() => { setMsg({ ok: true, text: `${a.deviceId} revoked` }); refresh(); })
      .catch((e) => setMsg({ ok: false, text: e.message }));
  };
  const issue = (e: FormEvent) => {
    e.preventDefault();
    issueCsv(form).then(() => { setMsg({ ok: true, text: `${form.count} activations issued for ${form.customer}; the CSV with the tokens was downloaded. Flash each token into its device.` }); refresh(); })
      .catch((err) => setMsg({ ok: false, text: err.message }));
  };

  return (
    <>
      <PageHeader title="Licensing" sub="Each device carries a signed activation, prepaid for 5 years. Devices whose activation has expired or been revoked can no longer connect." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}
      <div className="stats">
        <Stat label="Active" value={s?.active ?? "–"} tone="good" />
        <Stat label="Expiring within 90 days" value={s?.expiring90d ?? "–"} tone={s?.expiring90d ? "warn" : undefined} sub="renew before expiry" />
        <Stat label="Expired" value={s?.expired ?? "–"} tone={s?.expired ? "bad" : undefined} />
        <Stat label="Revoked" value={s?.revoked ?? "–"} />
      </div>
      <Card title="Activations" actions={
        <div className="row-gap">
          <input type="search" placeholder="Device or customer" value={q} onChange={(e) => setQ(e.target.value)} />
          <select value={filter} onChange={(e) => setFilter(e.target.value as typeof filter)}>
            <option value="">All statuses</option><option value="active">Active</option><option value="expiring">Expiring</option>
            <option value="expired">Expired</option><option value="revoked">Revoked</option>
          </select>
        </div>}>
        {rows.length === 0 ? <Empty>No activations match.</Empty> : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Device</th>{isPlatform(me) && <th>Customer</th>}<th>Plan</th><th>Issued</th><th>Expires</th><th className="num">Days left</th><th>Last seen</th><th>Status</th><th></th></tr></thead>
              <tbody>
                {rows.slice(0, 500).map((a) => (
                  <tr key={a.tokenId}>
                    <td><a href={`/devices/${a.deviceId}`}>{a.deviceId}</a></td>
                    {isPlatform(me) && <td>{a.customer}</td>}
                    <td>{a.plan}</td>
                    <td>{fmtDate(a.issuedAt)} <span className="muted small">by {a.issuedBy}</span></td>
                    <td>{fmtDate(a.expiresAt)}</td>
                    <td className="num">{a.status === "revoked" ? "–" : a.daysLeft}</td>
                    <td>{a.lastSeen ? ago(a.lastSeen) : <span className="muted">never</span>}</td>
                    <td><Pill tone={tone[a.status]}>{a.status}</Pill></td>
                    <td className="num">{atLeast(me, "admin") && a.status !== "revoked" && <button className="btn danger" onClick={() => revoke(a)}>Revoke</button>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {rows.length > 500 && <p className="muted small">Showing 500 of {rows.length}. Narrow the search to see more.</p>}
          </div>
        )}
      </Card>
      {isPlatform(me) && atLeast(me, "admin") && (
        <Card title="Issue activations">
          {me?.canIssue ? (
            <form className="form" onSubmit={issue}>
              <div className="form-row">
                <label>Customer
                  <select required value={form.customer} onChange={(e) => setForm({ ...form, customer: e.target.value })}>
                    <option value="">Choose…</option>
                    {(customers ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </select>
                </label>
                <label>Device ID prefix<input required placeholder="PUMP" value={form.prefix} onChange={(e) => setForm({ ...form, prefix: e.target.value })} /></label>
                <label>How many<input type="number" min={1} max={5000} value={form.count} onChange={(e) => setForm({ ...form, count: +e.target.value })} /></label>
                <label>Years<input type="number" min={1} max={10} value={form.years} onChange={(e) => setForm({ ...form, years: +e.target.value })} /></label>
              </div>
              <p className="muted small">Devices are numbered {form.prefix || "PREFIX"}-0001, -0002… continuing after existing ones. A CSV with one token per device downloads once; tokens are not stored on the server.</p>
              <button className="btn primary" type="submit">Issue and download CSV</button>
            </form>
          ) : (
            <p className="muted">Issuing from the console is off on this server. Issue with <code>teloro-license fleet -key license.key -customer &lt;id&gt; -n &lt;count&gt;</code>, or start the server with <code>TELORO_LICENSE_KEY</code>. Activations issued offline appear here when each device first connects.</p>
          )}
        </Card>
      )}
    </>
  );
}
