import { Link } from "react-router-dom";
import { useState } from "react";
import { Campaign, FleetEvent, Overview as O, usePoll, ago, atLeast, isPlatform } from "../api";
import { AddDeviceDialog } from "../components/DeviceDialogs";
import { useSession } from "../session";
import { BarList, Card, ErrorNote, PageHeader, Pill, ProgressStack, Stat } from "../components/ui";

export default function Overview() {
  const { data: o, error } = usePoll<O>("/api/overview", 5000);
  const { data: events } = usePoll<FleetEvent[]>("/api/events?limit=200", 5000);
  const { me } = useSession();
  const platform = isPlatform(me);
  const [adding, setAdding] = useState(false);
  const { data: campaigns } = usePoll<Campaign[]>(platform ? "/api/campaigns" : null, 5000);
  const alerts = (events ?? []).filter((e) => e.level !== "info").slice(0, 8);
  const active = (campaigns ?? []).filter((c) => c.state === "running" || c.state === "paused");
  const pctOnline = o && o.devices ? Math.round((o.online / o.devices) * 100) : 0;

  return (
    <>
      <PageHeader
        title="Fleet overview"
        sub={platform ? "Every device across all customers, updated live." : `Every ${me?.customer?.name ?? ""} device, updated live.`}
        actions={<>
          <Link className="btn" to="/devices">View devices</Link>
          {atLeast(me, "admin") && <button className="btn primary" onClick={() => setAdding(true)}>+ Add device</button>}
        </>}
      />
      {adding && <AddDeviceDialog onClose={() => setAdding(false)} />}
      <ErrorNote error={error} />
      <div className="stats">
        <Stat label="Devices" value={o?.devices ?? "–"} sub={platform ? `${o?.customers.length ?? 0} customers · ${o?.groups.length ?? 0} groups` : `${o?.groups.length ?? 0} groups`} />
        <Stat label="Online" value={o ? `${pctOnline}%` : "–"} sub={`${o?.online ?? 0} online · ${o?.offline ?? 0} offline`} tone={pctOnline >= 95 ? "good" : pctOnline >= 85 ? "warn" : "bad"} />
        <Stat label="Buffered on devices" value={o?.bufferedBatches ?? "–"} sub="batches waiting to upload" tone={o && o.bufferedBatches > 0 ? "warn" : "good"} />
        <Stat label="Alerts (24 h)" value={o?.alerts24h ?? "–"} sub={`${o?.events24h ?? 0} events in total`} tone={o && o.alerts24h > 0 ? "warn" : "good"} />
        <Stat label="Activations expiring" value={o?.activationsExpiring90d ?? "–"} sub="within 90 days" tone={o && o.activationsExpiring90d > 0 ? "warn" : "good"} />
      </div>

      <div className="grid-3">
        <Card title="Connectivity">
          <div className="health">
            <div className="health-bar">
              <div className="seg-good" style={{ width: `${pctOnline}%` }} />
              <div className="seg-bad" style={{ width: `${100 - pctOnline}%` }} />
            </div>
            <div className="legend">
              <span><i className="seg-good" /> Online {o?.online ?? 0}</span>
              <span><i className="seg-bad" /> Offline {o?.offline ?? 0}</span>
            </div>
          </div>
          {platform && <h4 className="sub-h">By customer</h4>}
          {platform && o && <BarList data={o.byCustomer} />}
        </Card>
        <Card title="Devices by group">{o && <BarList data={o.byGroup} />}</Card>
        <Card title="Firmware in use">{o && <BarList data={o.byFirmware} />}</Card>
      </div>

      <div className="grid-2">
        <Card title="Recent alerts" actions={<Link to="/events">All events →</Link>}>
          {alerts.length === 0 ? (
            <div className="empty">No alerts. All quiet.</div>
          ) : (
            <ul className="feed">
              {alerts.map((e) => (
                <li key={e.id}>
                  <Pill tone={e.level === "error" ? "bad" : "warn"}>{e.level}</Pill>
                  <div>
                    <div><b>{e.name}</b> {e.deviceId && <Link to={`/devices/${e.deviceId}`}>{e.deviceId}</Link>}</div>
                    <div className="muted small">{e.data} · {ago(e.at)}</div>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Card>
        {platform && <Card title="Active OTA campaigns" actions={<Link to="/ota">Manage →</Link>}>
          {active.length === 0 ? (
            <div className="empty">No rollouts in progress.</div>
          ) : (
            active.map((c) => {
              const done = (c.progress.installed ?? 0) + (c.progress.rolled_back ?? 0) + (c.progress.failed ?? 0);
              return (
                <div key={c.id} className="camp-mini">
                  <div className="row-between">
                    <span><b>{c.firmware}</b> → {c.group}</span>
                    <Pill tone={c.state === "running" ? "info" : "warn"}>{c.state}</Pill>
                  </div>
                  <ProgressStack progress={c.progress} total={c.total} />
                  <div className="muted small">{done} of {c.total} finished</div>
                </div>
              );
            })
          )}
        </Card>}
      </div>
    </>
  );
}
