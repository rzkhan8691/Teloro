import { FormEvent, useState } from "react";
import { Alert, Customer, Rule, ago, atLeast, del, isPlatform, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill, Stat } from "../components/ui";
import { useSession } from "../session";

const sevTone = { info: "info", warn: "warn", critical: "bad" } as const;

function duration(s: number) {
  if (!s) return "immediately";
  if (s % 3600 === 0) return `for ${s / 3600} h`;
  if (s % 60 === 0) return `for ${s / 60} min`;
  return `for ${s} s`;
}

export function describe(r: Rule) {
  return r.kind === "offline" ? `No data for ${Math.round(r.forSeconds / 60)} min` : `${r.variable} ${r.op} ${r.threshold} ${duration(r.forSeconds)}`;
}

const blank = { name: "", kind: "threshold" as Rule["kind"], variable: "temperature", op: ">", threshold: 30, minutes: 0, devices: "*", severity: "warn" as Rule["severity"], customer: "" };

export default function Alerts() {
  const { me } = useSession();
  const [state, setState] = useState<"firing" | "">("firing");
  const { data: alerts, error, refresh } = usePoll<Alert[]>(`/api/alerts?state=${state}`, 5000);
  const { data: rules, refresh: refreshRules } = usePoll<Rule[]>("/api/rules", 10000);
  const { data: customers } = usePoll<Customer[]>(isPlatform(me) ? "/api/customers" : null, 60000);
  const [form, setForm] = useState(blank);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const canEdit = atLeast(me, "operator");

  const act = (p: Promise<unknown>, ok?: string) =>
    p.then(() => { if (ok) setMsg({ ok: true, text: ok }); refresh(); refreshRules(); }).catch((e) => setMsg({ ok: false, text: e.message }));

  const create = (e: FormEvent) => {
    e.preventDefault();
    const body = {
      name: form.name, kind: form.kind, devices: form.devices || "*", severity: form.severity, customer: form.customer,
      forSeconds: Math.round(form.minutes * 60),
      ...(form.kind === "threshold" ? { variable: form.variable, op: form.op, threshold: +form.threshold } : {}),
    };
    act(post("/api/rules", body), `Rule "${form.name}" created`).then(() => setForm(blank));
  };

  const firing = (alerts ?? []).filter((a) => a.state === "firing");
  const unacked = firing.filter((a) => !a.ackedAt).length;
  const critical = firing.filter((a) => a.severity === "critical").length;

  return (
    <>
      <PageHeader title="Alerts & rules" sub="Rules watch every reading as it arrives. Alerts also go to your webhooks as alert.fired and alert.resolved." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}
      <div className="stats">
        <Stat label="Firing now" value={firing.length} tone={firing.length ? "warn" : "good"} />
        <Stat label="Critical" value={critical} tone={critical ? "bad" : undefined} />
        <Stat label="Not acknowledged" value={unacked} />
        <Stat label="Rules" value={rules?.length ?? "–"} sub={`${(rules ?? []).filter((r) => r.enabled).length} enabled`} />
      </div>

      <Card title="Alerts" actions={
        <div className="seg">
          <button className={state === "firing" ? "on" : ""} onClick={() => setState("firing")}>Firing</button>
          <button className={state === "" ? "on" : ""} onClick={() => setState("")}>All</button>
        </div>}>
        {alerts && alerts.length === 0 ? <Empty>{state === "firing" ? "Nothing is firing." : "No alerts yet."}</Empty> : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Severity</th><th>Device</th><th>Rule</th><th>Detail</th><th>Started</th><th>State</th><th></th></tr></thead>
              <tbody>
                {(alerts ?? []).map((a) => (
                  <tr key={a.id}>
                    <td><Pill tone={sevTone[a.severity]}>{a.severity}</Pill></td>
                    <td><a href={`/devices/${a.deviceId}`}>{a.deviceId}</a>{isPlatform(me) && a.customer && <div className="muted small">{a.customer}</div>}</td>
                    <td>{a.ruleName}</td>
                    <td>{a.message}</td>
                    <td title={a.startedAt}>{ago(a.startedAt)}</td>
                    <td>
                      {a.state === "firing" ? <Pill tone="warn">firing</Pill> : <Pill tone="muted">resolved {a.resolvedAt && ago(a.resolvedAt)}</Pill>}
                      {a.ackedBy && <div className="muted small">ack by {a.ackedBy}</div>}
                    </td>
                    <td className="num">{canEdit && !a.ackedAt && <button className="btn" onClick={() => act(post(`/api/alerts/${a.id}/ack`))}>Acknowledge</button>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      <div className="grid-2">
        <Card title="Rules">
          {rules && rules.length === 0 ? <Empty>No rules yet. Add one to start alerting.</Empty> : (
            <table className="table">
              <thead><tr><th>Rule</th><th>Condition</th><th>Devices</th><th>Firing</th><th></th></tr></thead>
              <tbody>
                {(rules ?? []).map((r) => (
                  <tr key={r.id} className={r.enabled ? "" : "dim"}>
                    <td><b>{r.name}</b> <Pill tone={sevTone[r.severity]}>{r.severity}</Pill>
                      {isPlatform(me) && <div className="muted small">{r.customer || "all customers"}</div>}</td>
                    <td>{describe(r)}</td>
                    <td><code>{r.devices}</code></td>
                    <td className="num">{r.firing}</td>
                    <td className="num">
                      {canEdit && (
                        <div className="row-gap end">
                          <button className="btn" onClick={() => act(post(`/api/rules/${r.id}/${r.enabled ? "disable" : "enable"}`))}>{r.enabled ? "Disable" : "Enable"}</button>
                          <button className="btn danger" onClick={() => confirmDelete(r) && act(del(`/api/rules/${r.id}`), `Rule "${r.name}" deleted`)}>Delete</button>
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Card>

        {canEdit && (
          <Card title="New rule">
            <form className="form" onSubmit={create}>
              <label>Name<input required placeholder="e.g. Pump overheating" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></label>
              <div className="form-row">
                <label>Type
                  <select value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value as Rule["kind"], minutes: e.target.value === "offline" ? 10 : 0 })}>
                    <option value="threshold">Variable crosses a value</option>
                    <option value="offline">Device goes silent</option>
                  </select>
                </label>
                <label>Severity
                  <select value={form.severity} onChange={(e) => setForm({ ...form, severity: e.target.value as Rule["severity"] })}>
                    <option value="info">info</option><option value="warn">warn</option><option value="critical">critical</option>
                  </select>
                </label>
              </div>
              {form.kind === "threshold" && (
                <div className="form-row">
                  <label>Variable<input required value={form.variable} onChange={(e) => setForm({ ...form, variable: e.target.value })} /></label>
                  <label>Operator
                    <select value={form.op} onChange={(e) => setForm({ ...form, op: e.target.value })}>
                      {[">", ">=", "<", "<=", "==", "!="].map((o) => <option key={o}>{o}</option>)}
                    </select>
                  </label>
                  <label>Value<input required type="number" step="any" value={form.threshold} onChange={(e) => setForm({ ...form, threshold: +e.target.value })} /></label>
                </div>
              )}
              <div className="form-row">
                <label>{form.kind === "offline" ? "Silent for (minutes)" : "Must hold for (minutes, 0 = at once)"}
                  <input type="number" min={form.kind === "offline" ? 1 : 0} step="any" value={form.minutes} onChange={(e) => setForm({ ...form, minutes: +e.target.value })} />
                </label>
                <label>Devices (IDs, * wildcard)<input value={form.devices} onChange={(e) => setForm({ ...form, devices: e.target.value })} /></label>
              </div>
              {isPlatform(me) && (
                <label>Customer
                  <select value={form.customer} onChange={(e) => setForm({ ...form, customer: e.target.value })}>
                    <option value="">All customers</option>
                    {(customers ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </select>
                </label>
              )}
              <button className="btn primary" type="submit">Create rule</button>
            </form>
          </Card>
        )}
      </div>
    </>
  );
}

function confirmDelete(r: Rule) {
  return window.confirm(`Delete rule "${r.name}"? Its alert history is deleted too.`);
}
