import { FormEvent, ReactNode, useEffect, useMemo, useRef, useState } from "react";
import type { Point } from "../api";

export function Card({ title, actions, children, className = "" }: { title?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`card ${className}`}>
      {(title || actions) && (
        <header className="card-head">
          <h3>{title}</h3>
          <div className="card-actions">{actions}</div>
        </header>
      )}
      {children}
    </section>
  );
}

export function Stat({ label, value, sub, tone }: { label: string; value: ReactNode; sub?: ReactNode; tone?: "good" | "warn" | "bad" }) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <div className="stat-label">{label}</div>
      <div className="stat-value">{value}</div>
      {sub && <div className="stat-sub">{sub}</div>}
    </div>
  );
}

export function Pill({ tone, children }: { tone: "good" | "warn" | "bad" | "muted" | "info"; children: ReactNode }) {
  return <span className={`pill ${tone}`}>{children}</span>;
}

export function OnlineDot({ online }: { online: boolean }) {
  return <span className={`dot ${online ? "on" : "off"}`} title={online ? "Online" : "Offline"} />;
}

export function PageHeader({ title, sub, actions }: { title: string; sub?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="page-head">
      <div>
        <h1>{title}</h1>
        {sub && <p className="muted">{sub}</p>}
      </div>
      <div className="page-actions">{actions}</div>
    </div>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}

export function ErrorNote({ error }: { error: string | null }) {
  return error ? <div className="error-note">Could not load: {error}</div> : null;
}

/** Horizontal bars for a breakdown (counts by group, firmware, customer). */
export function BarList({ data, total }: { data: Record<string, number>; total?: number }) {
  const rows = Object.entries(data).sort((a, b) => b[1] - a[1]);
  const max = total ?? Math.max(1, ...rows.map((r) => r[1]));
  return (
    <ul className="barlist">
      {rows.map(([k, v]) => (
        <li key={k}>
          <div className="barlist-label"><span>{k}</span><b>{v}</b></div>
          <div className="barlist-track"><div style={{ width: `${(v / max) * 100}%` }} /></div>
        </li>
      ))}
    </ul>
  );
}

/** Stacked bar of OTA progress states. */
export function ProgressStack({ progress, total }: { progress: Record<string, number>; total: number }) {
  const order: [string, string][] = [
    ["installed", "seg-good"], ["downloading", "seg-info"], ["notified", "seg-info2"],
    ["rolled_back", "seg-bad"], ["failed", "seg-bad2"], ["pending", "seg-muted"],
  ];
  return (
    <div className="stack" role="img" aria-label="Rollout progress">
      {order.map(([k, cls]) => {
        const v = progress[k] ?? 0;
        return v > 0 ? <div key={k} className={cls} style={{ width: `${(v / Math.max(1, total)) * 100}%` }} title={`${k.replace("_", " ")}: ${v}`} /> : null;
      })}
    </div>
  );
}

export function Sparkline({ points, width = 120, height = 32 }: { points: Point[]; width?: number; height?: number }) {
  const d = useMemo(() => {
    if (points.length < 2) return "";
    const vs = points.map((p) => p.v);
    const lo = Math.min(...vs), hi = Math.max(...vs), span = hi - lo || 1;
    return points.map((p, i) => `${i ? "L" : "M"}${((i / (points.length - 1)) * width).toFixed(1)},${(height - 2 - ((p.v - lo) / span) * (height - 4)).toFixed(1)}`).join("");
  }, [points, width, height]);
  return (
    <svg width={width} height={height} className="spark" aria-hidden>
      <path d={d} />
    </svg>
  );
}

function niceTicks(lo: number, hi: number, n = 4) {
  const span = hi - lo || 1;
  const step0 = span / n, mag = 10 ** Math.floor(Math.log10(step0));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= step0) ?? mag * 10;
  const start = Math.floor(lo / step) * step, out: number[] = [];
  for (let v = start; v <= hi + step * 0.001; v += step) out.push(+v.toFixed(6));
  return out;
}

/** Time-series line chart with axes and hover readout. */
export function LineChart({ points, unit, height = 240, limit }: { points: Point[]; unit?: string; height?: number; limit?: number }) {
  const [hover, setHover] = useState<number | null>(null);
  const W = 760, H = height, L = 48, R = 12, T = 12, B = 28;
  const geo = useMemo(() => {
    if (points.length < 2) return null;
    const ts = points.map((p) => new Date(p.t).getTime());
    const vs = points.map((p) => p.v);
    let lo = Math.min(...vs), hi = Math.max(...vs);
    if (limit !== undefined) { lo = Math.min(lo, limit); hi = Math.max(hi, limit); }
    const pad = (hi - lo) * 0.1 || 1; lo -= pad; hi += pad;
    const t0 = ts[0], t1 = ts[ts.length - 1];
    const x = (t: number) => L + ((t - t0) / (t1 - t0 || 1)) * (W - L - R);
    const y = (v: number) => T + (1 - (v - lo) / (hi - lo)) * (H - T - B);
    const path = points.map((p, i) => `${i ? "L" : "M"}${x(ts[i]).toFixed(1)},${y(p.v).toFixed(1)}`).join("");
    const area = `${path}L${x(t1)},${H - B}L${x(t0)},${H - B}Z`;
    const yt = niceTicks(lo, hi).filter((v) => v >= lo && v <= hi);
    const xt = [0, 0.25, 0.5, 0.75, 1].map((f) => t0 + f * (t1 - t0));
    return { ts, x, y, path, area, yt, xt, lo, hi };
  }, [points, H, limit]);
  if (!geo) return <Empty>Not enough data yet.</Empty>;
  const hp = hover !== null ? points[hover] : null;
  return (
    <div className="chart-wrap">
      <svg viewBox={`0 0 ${W} ${H}`} className="chart"
        onMouseLeave={() => setHover(null)}
        onMouseMove={(e) => {
          const r = (e.currentTarget as SVGSVGElement).getBoundingClientRect();
          const px = ((e.clientX - r.left) / r.width) * W;
          let best = 0, bd = Infinity;
          geo.ts.forEach((t, i) => { const d = Math.abs(geo.x(t) - px); if (d < bd) { bd = d; best = i; } });
          setHover(best);
        }}>
        {geo.yt.map((v) => (
          <g key={v}>
            <line x1={L} x2={W - R} y1={geo.y(v)} y2={geo.y(v)} className="grid" />
            <text x={L - 8} y={geo.y(v) + 4} className="tick" textAnchor="end">{v}</text>
          </g>
        ))}
        {geo.xt.map((t, i) => (
          <text key={i} x={geo.x(t)} y={H - 8} className="tick" textAnchor={i === 0 ? "start" : i === 4 ? "end" : "middle"}>
            {new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
          </text>
        ))}
        {limit !== undefined && (
          <g>
            <line x1={L} x2={W - R} y1={geo.y(limit)} y2={geo.y(limit)} className="limit" />
            <text x={W - R} y={geo.y(limit) - 5} className="tick limit-label" textAnchor="end">limit {limit}{unit ? ` ${unit}` : ""}</text>
          </g>
        )}
        <path d={geo.area} className="area" />
        <path d={geo.path} className="line" />
        {hp && hover !== null && (
          <g>
            <line x1={geo.x(geo.ts[hover])} x2={geo.x(geo.ts[hover])} y1={T} y2={H - B} className="cursor" />
            <circle cx={geo.x(geo.ts[hover])} cy={geo.y(hp.v)} r={4} className="pt" />
          </g>
        )}
      </svg>
      {hp && (
        <div className="chart-readout">
          <b>{hp.v}{unit ? ` ${unit}` : ""}</b> at {new Date(hp.t).toLocaleTimeString()}
        </div>
      )}
    </div>
  );
}

/** A modal dialog. Escape or the backdrop closes it. */
export function Dialog({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    const first = ref.current?.querySelector<HTMLElement>("input, select, textarea, button:not(.dialog-x)");
    first?.focus();
    const key = (e: KeyboardEvent) => e.key === "Escape" && close.current();
    window.addEventListener("keydown", key);
    return () => { window.removeEventListener("keydown", key); prev?.focus?.(); };
  }, []);
  return (
    <div className="dialog-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className={`dialog ${wide ? "wide" : ""}`} role="dialog" aria-modal="true" aria-label={title} ref={ref}>
        <div className="dialog-head">
          <h2>{title}</h2>
          <button className="dialog-x" aria-label="Close" onClick={onClose}>×</button>
        </div>
        {children}
      </div>
    </div>
  );
}

/** Asks before a step that cannot be undone; optionally the user types a word to confirm. */
export function ConfirmDialog({ title, children, confirmLabel, typeToConfirm, onConfirm, onClose }: {
  title: string; children: ReactNode; confirmLabel: string; typeToConfirm?: string;
  onConfirm: () => Promise<unknown>; onClose: () => void;
}) {
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const ready = !typeToConfirm || typed.trim() === typeToConfirm;
  const go = async (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    setBusy(true); setErr(null);
    try { await onConfirm(); onClose(); } catch (x) { setErr((x as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={title} onClose={onClose}>
      <form className="form" onSubmit={go}>
        <div className="dialog-body">{children}</div>
        {typeToConfirm && (
          <label><span>Type <code>{typeToConfirm}</code> to confirm</span>
            <input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
          </label>
        )}
        {err && <div className="error-note">{err}</div>}
        <div className="row-gap end">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn danger-solid" disabled={!ready || busy}>{busy ? "Working…" : confirmLabel}</button>
        </div>
      </form>
    </Dialog>
  );
}
