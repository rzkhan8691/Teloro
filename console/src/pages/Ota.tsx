import { FormEvent, useState } from "react";
import { Campaign, Firmware, Overview, ago, post, usePoll } from "../api";
import { Card, Empty, ErrorNote, PageHeader, Pill, ProgressStack } from "../components/ui";

const stateTone = { running: "info", paused: "warn", aborted: "bad", completed: "good" } as const;

function CampaignRow({ c, onChange }: { c: Campaign; onChange: () => void }) {
  const [err, setErr] = useState<string | null>(null);
  const act = (a: string) => post(`/api/campaigns/${c.id}/${a}`).then(onChange).catch((e) => setErr(e.message));
  const p = c.progress;
  const done = (p.installed ?? 0) + (p.rolled_back ?? 0) + (p.failed ?? 0);
  return (
    <div className="campaign">
      <div className="row-between">
        <div>
          <b>{c.firmware}</b> → {c.group} <span className="muted small">· {c.id} · started {ago(c.createdAt)} by {c.createdBy}</span>
        </div>
        <div className="row-gap">
          <Pill tone={stateTone[c.state]}>{c.state}</Pill>
          {c.state === "running" && <button className="btn" onClick={() => act("pause")}>Pause</button>}
          {c.state === "paused" && <button className="btn primary" onClick={() => act("resume")}>Resume</button>}
          {(c.state === "running" || c.state === "paused") && <button className="btn danger" onClick={() => act("abort")}>Abort</button>}
        </div>
      </div>
      <ProgressStack progress={p} total={c.total} />
      <div className="legend">
        <span><i className="seg-good" /> Installed {p.installed ?? 0}</span>
        <span><i className="seg-info" /> Downloading {p.downloading ?? 0}</span>
        <span><i className="seg-info2" /> Notified {p.notified ?? 0}</span>
        <span><i className="seg-bad" /> Rolled back {(p.rolled_back ?? 0) + (p.failed ?? 0)}</span>
        <span><i className="seg-muted" /> Waiting {p.pending ?? 0}</span>
        <span className="muted">{done}/{c.total} done · {c.waves} waves · canary {c.plan.CanaryPercent}% · pauses above {Math.round(c.plan.MaxFailureRate * 100)}% failures</span>
      </div>
      {err && <div className="error-note">{err}</div>}
    </div>
  );
}

export default function Ota() {
  const { data: fw, refresh: refreshFw } = usePoll<Firmware[]>("/api/firmware", 10000);
  const { data: campaigns, error, refresh } = usePoll<Campaign[]>("/api/campaigns", 2000);
  const { data: o } = usePoll<Overview>("/api/overview", 30000);
  const [upload, setUpload] = useState({ version: "", group: "", notes: "" });
  const [plan, setPlan] = useState({ firmware: "", group: "", canaryPercent: 5, waveSize: 0, maxFailureRate: 10 });
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);

  const doUpload = async (e: FormEvent) => {
    e.preventDefault();
    try {
      await post("/api/firmware", upload);
      setMsg({ ok: true, text: `Firmware ${upload.version} added for ${upload.group}` });
      setUpload({ version: "", group: "", notes: "" });
      refreshFw();
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };
  const doCampaign = async (e: FormEvent) => {
    e.preventDefault();
    try {
      const c = await post<Campaign>("/api/campaigns", { ...plan, maxFailureRate: plan.maxFailureRate / 100 });
      setMsg({ ok: true, text: `Campaign ${c.id} started: ${c.firmware} to ${c.total} devices` });
      refresh();
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };
  const groupFw = (fw ?? []).filter((f) => !plan.group || f.group === plan.group);
  const targets = plan.group && o ? o.byGroup[plan.group] ?? 0 : 0;

  return (
    <>
      <PageHeader title="OTA updates" sub="Signed firmware, rolled out in waves with automatic pause and per-device rollback." />
      <ErrorNote error={error} />
      {msg && <div className={msg.ok ? "ok-note" : "error-note"}>{msg.text}</div>}

      <Card title="Campaigns">
        {campaigns && campaigns.length === 0 ? <Empty>No campaigns yet. Start one below.</Empty> : campaigns?.map((c) => <CampaignRow key={c.id} c={c} onChange={refresh} />)}
      </Card>

      <div className="grid-2">
        <Card title="Start a rollout">
          <form className="form" onSubmit={doCampaign}>
            <label>Device group
              <select required value={plan.group} onChange={(e) => setPlan({ ...plan, group: e.target.value, firmware: "" })}>
                <option value="">Choose…</option>
                {o?.groups.map((g) => <option key={g}>{g}</option>)}
              </select>
            </label>
            <label>Firmware
              <select required value={plan.firmware} onChange={(e) => setPlan({ ...plan, firmware: e.target.value })}>
                <option value="">Choose…</option>
                {groupFw.map((f) => <option key={f.group + f.version} value={f.version}>{f.version} · {f.notes}</option>)}
              </select>
            </label>
            <div className="form-row">
              <label>Canary wave (%)
                <input type="number" min={0} max={100} value={plan.canaryPercent} onChange={(e) => setPlan({ ...plan, canaryPercent: +e.target.value })} />
              </label>
              <label>Later wave size (0 = all)
                <input type="number" min={0} value={plan.waveSize} onChange={(e) => setPlan({ ...plan, waveSize: +e.target.value })} />
              </label>
              <label>Pause above failures (%)
                <input type="number" min={1} max={100} value={plan.maxFailureRate} onChange={(e) => setPlan({ ...plan, maxFailureRate: +e.target.value })} />
              </label>
            </div>
            <p className="muted small">
              {plan.group ? `Targets up to ${targets} devices in ${plan.group} not already on this version. ` : ""}
              Offline devices update when they reconnect.
            </p>
            <button className="btn primary" type="submit">Start rollout</button>
          </form>
        </Card>

        <Card title="Firmware library">
          <form className="form inline" onSubmit={doUpload}>
            <input required placeholder="Version, e.g. 2.4.0" value={upload.version} onChange={(e) => setUpload({ ...upload, version: e.target.value })} />
            <select required value={upload.group} onChange={(e) => setUpload({ ...upload, group: e.target.value })}>
              <option value="">Group…</option>
              {o?.groups.map((g) => <option key={g}>{g}</option>)}
            </select>
            <input placeholder="Release notes" value={upload.notes} onChange={(e) => setUpload({ ...upload, notes: e.target.value })} />
            <button className="btn" type="submit">Add release</button>
          </form>
          <p className="muted small">Images are signed with <code>teloro-fwsign</code> before upload; devices refuse unsigned or altered images.</p>
          <table className="table">
            <thead><tr><th>Version</th><th>Group</th><th>Notes</th><th className="num">Size</th><th>Uploaded</th></tr></thead>
            <tbody>
              {(fw ?? []).map((f) => (
                <tr key={f.group + f.version}>
                  <td><code>{f.version}</code></td><td>{f.group}</td><td>{f.notes}</td>
                  <td className="num">{f.sizeBytes ? `${Math.round(f.sizeBytes / 1024)} KB` : "–"}</td>
                  <td>{ago(f.uploadedAt)} · {f.uploadedBy}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      </div>
    </>
  );
}
