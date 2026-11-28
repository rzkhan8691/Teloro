import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { FleetEvent, api, useEventStream } from "../api";
import { Card, PageHeader, Pill } from "../components/ui";

const MAX = 500;

export default function Events() {
  const [events, setEvents] = useState<FleetEvent[]>([]);
  const [paused, setPaused] = useState(false);
  const [filter, setFilter] = useState("");
  const [level, setLevel] = useState("");
  const buffer = useRef<FleetEvent[]>([]);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;

  useEffect(() => {
    api<FleetEvent[]>("/api/events?limit=200").then(setEvents).catch(() => {});
  }, []);

  const live = useEventStream((e) => {
    if (pausedRef.current) {
      buffer.current.unshift(e);
      return;
    }
    setEvents((prev) => [e, ...prev].slice(0, MAX));
  });

  const resume = () => {
    setEvents((prev) => [...buffer.current, ...prev].slice(0, MAX));
    buffer.current = [];
    setPaused(false);
  };

  const f = filter.toLowerCase();
  const shown = events.filter(
    (e) => (!level || e.level === level) && (!f || `${e.name} ${e.deviceId ?? ""} ${e.customer ?? ""} ${e.data}`.toLowerCase().includes(f)),
  );

  const exportCsv = () => {
    const rows = [["time", "level", "event", "device", "customer", "data"], ...shown.map((e) => [e.at, e.level, e.name, e.deviceId ?? "", e.customer ?? "", e.data])];
    const csv = rows.map((r) => r.map((c) => `"${String(c).replace(/"/g, '""')}"`).join(",")).join("\n");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([csv], { type: "text/csv" }));
    a.download = "teloro-events.csv";
    a.click();
  };

  return (
    <>
      <PageHeader
        title="Live events"
        sub={<><span className={`dot ${live ? "on" : "off"}`} /> {live ? "Streaming from the fleet" : "Reconnecting…"}{paused && ` · paused, ${buffer.current.length} new`}</>}
        actions={<>
          {paused ? <button className="btn primary" onClick={resume}>Resume</button> : <button className="btn" onClick={() => setPaused(true)}>Pause</button>}
          <button className="btn" onClick={exportCsv}>Export CSV</button>
        </>}
      />
      <Card>
        <div className="filters">
          <input type="search" placeholder="Filter by event, device, customer or text" value={filter} onChange={(e) => setFilter(e.target.value)} />
          <select value={level} onChange={(e) => setLevel(e.target.value)}>
            <option value="">All levels</option>
            <option value="info">Info</option>
            <option value="warn">Warning</option>
            <option value="error">Error</option>
          </select>
        </div>
        <div className="table-wrap">
          <table className="table events">
            <thead><tr><th>Time</th><th>Level</th><th>Event</th><th>Device</th><th>Customer</th><th>Details</th></tr></thead>
            <tbody>
              {shown.map((e) => (
                <tr key={e.id} className={`lvl-${e.level}`}>
                  <td className="mono">{new Date(e.at).toLocaleTimeString()}</td>
                  <td><Pill tone={e.level === "error" ? "bad" : e.level === "warn" ? "warn" : "muted"}>{e.level}</Pill></td>
                  <td><b>{e.name}</b></td>
                  <td>{e.deviceId ? <Link to={`/devices/${e.deviceId}`}>{e.deviceId}</Link> : <span className="muted">platform</span>}</td>
                  <td>{e.customer ?? ""}</td>
                  <td>{e.data}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {shown.length === 0 && <div className="empty">No events match.</div>}
      </Card>
    </>
  );
}
