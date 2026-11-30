import { useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { Device, FleetEvent, Point, ago, api, atLeast, fmtUptime, fmtValue, post, usePoll } from "../api";
import { RemoveDeviceDialog } from "../components/DeviceDialogs";
import { useSession } from "../session";
import { Card, ErrorNote, LineChart, OnlineDot, PageHeader, Pill, Sparkline } from "../components/ui";

function VarCard({ id, name, value, selected, onSelect }: { id: string; name: string; value: Device["vars"][string]; selected: boolean; onSelect: () => void }) {
  const { data } = usePoll<Point[]>(`/api/devices/${id}/series/${encodeURIComponent(name)}`, 10000);
  return (
    <button className={`var-card ${selected ? "selected" : ""}`} onClick={onSelect}>
      <div className="muted small">{name}</div>
      <div className="var-value">{fmtValue(value)}</div>
      <Sparkline points={(data ?? []).slice(-60)} />
    </button>
  );
}

export default function DeviceDetail() {
  const { id = "" } = useParams();
  const { data: d, error, refresh } = usePoll<Device>(`/api/devices/${id}`, 3000);
  const { data: events } = usePoll<FleetEvent[]>(`/api/devices/${id}/events?limit=50`, 3000);
  const [sel, setSel] = useState<string | null>(null);
  const [series, setSeries] = useState<Point[]>([]);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [removing, setRemoving] = useState(false);
  const { me } = useSession();
  const navigate = useNavigate();
  const vars = d ? Object.keys(d.vars).sort() : [];
  const current = sel ?? vars[0] ?? null;

  useEffect(() => {
    if (!current) return;
    let alive = true;
    const load = () => api<Point[]>(`/api/devices/${id}/series/${encodeURIComponent(current)}`).then((p) => alive && setSeries(p)).catch(() => {});
    load();
    const t = setInterval(load, 5000);
    return () => { alive = false; clearInterval(t); };
  }, [id, current]);

  const call = async (fn: string) => {
    setMsg(null);
    try {
      await post(`/api/devices/${id}/functions/${fn}`);
      setMsg({ ok: true, text: `${fn} sent to ${id}` });
      refresh();
    } catch (e) {
      setMsg({ ok: false, text: String((e as Error).message) });
    }
  };

  if (error && !d) return <ErrorNote error={error} />;
  if (!d) return <div className="empty">Loading…</div>;
  const days = Math.round((new Date(d.activationExpires).getTime() - Date.now()) / 86400000);

  return (
    <>
      <div className="crumbs"><Link to="/devices">Devices</Link> / {d.id}</div>
      <PageHeader
        title={d.name}
        sub={<><OnlineDot online={d.online} /> {d.online ? "Online" : `Offline, last seen ${ago(d.lastSeen)}`} · {d.id} · {d.customer}, {d.site}</>}
        actions={<>
          {d.functions.map((f) => (
            <button key={f} className="btn" disabled={!d.online} onClick={() => call(f)} title={d.online ? `Call ${f}` : "Device is offline"}>
              {f.replace("_", " ")}
            </button>
          ))}
          {atLeast(me, "admin") && <button className="btn danger" onClick={() => setRemoving(true)}>Remove device</button>}
        </>}
      />
      {removing && <RemoveDeviceDialog id={d.id} name={d.name} onClose={() => setRemoving(false)} onRemoved={() => navigate("/devices", { replace: true })} />}
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}

      <div className="grid-detail">
        <div>
          <div className="var-grid">
            {vars.map((v) => (
              <VarCard key={v} id={id} name={v} value={d.vars[v]} selected={v === current} onSelect={() => setSel(v)} />
            ))}
          </div>
          <Card title={current ? `${current} · last hour` : "History"}>
            <LineChart points={series} unit={current ? d.vars[current]?.unit : undefined} />
          </Card>
        </div>
        <div>
          <Card title="Device">
            <dl className="kv">
              <dt>Group</dt><dd>{d.group}</dd>
              <dt>Board</dt><dd>{d.board}</dd>
              <dt>Firmware</dt><dd><code>{d.firmware}</code></dd>
              <dt>Signal</dt><dd>{d.signalDbm} dBm</dd>
              <dt>Uptime</dt><dd>{fmtUptime(d.uptimeSec)}</dd>
              <dt>Buffered</dt><dd>{d.outboxPending} batches</dd>
              <dt>Activation</dt>
              <dd>
                {new Date(d.activationExpires).toLocaleDateString()}{" "}
                <Pill tone={days < 0 ? "bad" : days < 90 ? "warn" : "good"}>{days < 0 ? "expired" : `${days} days left`}</Pill>
              </dd>
              <dt>Tags</dt><dd>{d.tags.join(", ") || "–"}</dd>
            </dl>
          </Card>
          <Card title="Events">
            <ul className="feed compact">
              {(events ?? []).map((e) => (
                <li key={e.id}>
                  <Pill tone={e.level === "error" ? "bad" : e.level === "warn" ? "warn" : "muted"}>{e.level}</Pill>
                  <div>
                    <div><b>{e.name}</b></div>
                    <div className="muted small">{e.data} · {ago(e.at)}</div>
                  </div>
                </li>
              ))}
              {events && events.length === 0 && <li className="muted">No events yet.</li>}
            </ul>
          </Card>
        </div>
      </div>
    </>
  );
}
