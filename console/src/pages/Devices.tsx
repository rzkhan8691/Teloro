import { useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Device, Overview, ago, atLeast, fmtValue, usePoll } from "../api";
import { AddDeviceDialog, RemoveDeviceDialog } from "../components/DeviceDialogs";
import { Card, Empty, ErrorNote, OnlineDot, PageHeader, Pill } from "../components/ui";
import { useSession } from "../session";

const PAGE = 50;

export default function Devices() {
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "", group = params.get("group") ?? "", customer = params.get("customer") ?? "", status = params.get("status") ?? "";
  const [page, setPage] = useState(0);
  const qs = new URLSearchParams({ q, group, customer, status }).toString();
  const { data: devices, error, refresh } = usePoll<Device[]>(`/api/devices?${qs}`, 5000);
  const { me } = useSession();
  const admin = atLeast(me, "admin");
  const [adding, setAdding] = useState(params.get("add") === "1");
  const [removing, setRemoving] = useState<Device | null>(null);
  const [msg, setMsg] = useState<string | null>(null);
  const { data: o } = usePoll<Overview>("/api/overview", 30000);
  const set = (k: string, v: string) => {
    const p = new URLSearchParams(params);
    v ? p.set(k, v) : p.delete(k);
    setParams(p, { replace: true });
    setPage(0);
  };
  const rows = devices ?? [];
  const shown = useMemo(() => rows.slice(page * PAGE, (page + 1) * PAGE), [rows, page]);
  const pages = Math.max(1, Math.ceil(rows.length / PAGE));

  return (
    <>
      <PageHeader
        title="Devices"
        sub={devices ? `${rows.length} devices match` : "Loading…"}
        actions={admin && <button className="btn primary" onClick={() => setAdding(true)}>+ Add device</button>}
      />
      <ErrorNote error={error} />
      {msg && <div className="ok-note">{msg}</div>}
      {adding && <AddDeviceDialog onClose={() => { setAdding(false); if (params.get("add")) set("add", ""); }} onAdded={refresh} />}
      {removing && (
        <RemoveDeviceDialog id={removing.id} name={removing.name} onClose={() => setRemoving(null)}
          onRemoved={() => { setMsg(`${removing.id} removed and its activation revoked.`); refresh(); }} />
      )}
      <Card>
        <div className="filters">
          <input type="search" placeholder="Search ID, name, site or tag" value={q} onChange={(e) => set("q", e.target.value)} />
          <select value={group} onChange={(e) => set("group", e.target.value)}>
            <option value="">All groups</option>
            {o?.groups.map((g) => <option key={g}>{g}</option>)}
          </select>
          <select value={customer} onChange={(e) => set("customer", e.target.value)}>
            <option value="">All customers</option>
            {o?.customers.map((c) => <option key={c}>{c}</option>)}
          </select>
          <select value={status} onChange={(e) => set("status", e.target.value)}>
            <option value="">Any status</option>
            <option value="online">Online</option>
            <option value="offline">Offline</option>
          </select>
        </div>
        {rows.length === 0 && devices ? (
          <Empty>
            {q || group || customer || status ? "No devices match these filters." : "No devices yet."}
            {admin && !(q || group || customer || status) && <div style={{ marginTop: 10 }}><button className="btn primary" onClick={() => setAdding(true)}>+ Add your first device</button></div>}
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th></th><th>Device</th><th>Customer · site</th><th>Group</th><th>Latest values</th>
                  <th>Firmware</th><th className="num">Signal</th><th className="num">Buffered</th><th>Last seen</th>
                  {admin && <th><span className="sr-only">Actions</span></th>}
                </tr>
              </thead>
              <tbody>
                {shown.map((d) => (
                  <tr key={d.id}>
                    <td><OnlineDot online={d.online} /></td>
                    <td><Link to={`/devices/${d.id}`}><b>{d.id}</b></Link><div className="muted small">{d.name}</div></td>
                    <td>{d.customer}<div className="muted small">{d.site}</div></td>
                    <td>{d.group}</td>
                    <td className="vals">
                      {Object.entries(d.vars).slice(0, 3).map(([k, v]) => (
                        <span key={k}><span className="muted">{k}</span> {fmtValue(v)}</span>
                      ))}
                    </td>
                    <td><code>{d.firmware}</code></td>
                    <td className="num">{d.signalDbm} dBm</td>
                    <td className="num">{d.outboxPending > 0 ? <Pill tone="warn">{d.outboxPending}</Pill> : "0"}</td>
                    <td>{d.online ? ago(d.lastSeen) : <span className="muted">{ago(d.lastSeen)}</span>}</td>
                    {admin && <td className="num"><button className="btn small danger" onClick={() => setRemoving(d)} aria-label={`Remove ${d.id}`}>Remove</button></td>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {pages > 1 && (
          <div className="pager">
            <button disabled={page === 0} onClick={() => setPage(page - 1)}>← Previous</button>
            <span>Page {page + 1} of {pages}</span>
            <button disabled={page + 1 >= pages} onClick={() => setPage(page + 1)}>Next →</button>
          </div>
        )}
      </Card>
    </>
  );
}
