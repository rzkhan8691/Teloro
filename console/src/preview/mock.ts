// In-browser stand-in for the Teloro server, used only by the clickable
// preview build (npm run build:preview). It answers the console's /api calls
// from a simulated fleet so the console can be explored without a backend.
// Nothing here ships in the real console build.
import type {
  Activation, Alert, AuditRow, Campaign, Customer, DeliveryRow, Device, FleetEvent, Firmware,
  Integration2, Invoice, Me, Plan, Point, Role, Rule, Subscription, User,
} from "../api";
import seedJson from "./devices.json";
import seedFirmware from "./firmware.json";
const seedDevices = seedJson as unknown as Device[];

const now = () => Date.now();
const iso = (ms: number) => new Date(ms).toISOString();
const DAY = 86400_000;
let rnd = 42;
const rand = () => ((rnd = (rnd * 1103515245 + 12345) % 2147483648) / 2147483648);

// ---------------------------------------------------------------- seed data
const customerIds: Record<string, string> = { "Nordvik Water": "nordvik", "Meridian Utilities": "meridian", "Alder Foods": "alder" };
const customers: Customer[] = [
  { id: "nordvik", name: "Nordvik Water", contact: "ops@nordvik.example", status: "active", createdAt: iso(now() - 220 * DAY), users: 0, devices: 0 },
  { id: "meridian", name: "Meridian Utilities", contact: "it@meridian.example", status: "active", createdAt: iso(now() - 160 * DAY), users: 0, devices: 0 },
  { id: "alder", name: "Alder Foods", contact: "facilities@alder.example", status: "active", createdAt: iso(now() - 95 * DAY), users: 0, devices: 0 },
];

const recordedAt = Math.max(...seedDevices.map((d) => new Date(d.lastSeen).getTime()));
const shift = now() - recordedAt;
const boards = ["ESP32-S3", "STM32U585 + BG95", "nRF9160", "RP2350 + W5500"];
const devices: Device[] = seedDevices.map((d, i) => {
  const at = (s: string) => iso(new Date(s).getTime() + shift);
  const vars: Device["vars"] = {};
  for (const [k, v] of Object.entries(d.vars)) vars[k] = { ...v, at: at(v.at) };
  return {
    ...d, customer: customerIds[d.customer] ?? d.customer, lastSeen: at(d.lastSeen), activationExpires: at(d.activationExpires),
    board: d.board.startsWith("RTL") ? boards[i % boards.length] : d.board, vars,
  };
});
const byId = new Map(devices.map((d) => [d.id, d]));

const users: User[] = [
  { id: "u1", email: "ops@teloro.io", name: "Teloro Ops", role: "admin", customer: "", disabled: false, createdAt: iso(now() - 300 * DAY), lastLogin: iso(now() - 60_000) },
  { id: "u2", email: "support@teloro.io", name: "Platform Support", role: "operator", customer: "", disabled: false, createdAt: iso(now() - 200 * DAY), lastLogin: iso(now() - 3 * 3600_000) },
  { id: "u3", email: "ingrid@nordvik.example", name: "Ingrid Lund", role: "admin", customer: "nordvik", disabled: false, createdAt: iso(now() - 210 * DAY), lastLogin: iso(now() - 26 * 3600_000) },
  { id: "u4", email: "control@nordvik.example", name: "Control Room", role: "operator", customer: "nordvik", disabled: false, createdAt: iso(now() - 180 * DAY), lastLogin: iso(now() - 900_000) },
  { id: "u5", email: "auditor@nordvik.example", name: "External Auditor", role: "viewer", customer: "nordvik", disabled: false, createdAt: iso(now() - 40 * DAY) },
  { id: "u6", email: "sam@meridian.example", name: "Sam Okafor", role: "admin", customer: "meridian", disabled: false, createdAt: iso(now() - 150 * DAY), lastLogin: iso(now() - 5 * 3600_000) },
  { id: "u7", email: "priya@alder.example", name: "Priya Nair", role: "admin", customer: "alder", disabled: false, createdAt: iso(now() - 90 * DAY), lastLogin: iso(now() - 2 * DAY) },
  { id: "u8", email: "night@alder.example", name: "Night Shift", role: "operator", customer: "alder", disabled: true, createdAt: iso(now() - 60 * DAY) },
];
let actor: User = users[0];
let signedIn = true;

const firmware: Firmware[] = (seedFirmware as Firmware[]).map((f) => ({ ...f, uploadedAt: iso(new Date(f.uploadedAt).getTime() + shift) }));
firmware.push({ version: "2.4.0", group: "Pump controllers", notes: "Faster reconnect after cellular drop-outs; smoother pressure filter", sizeBytes: 662_144, sha256: "9c4e1f0b7a2d5e83c6f14b9a0d27e5c81f3a6b4d9e2c7f05a8b1d3e6c9f42a7b", uploadedAt: iso(now() - 2 * 3600_000), uploadedBy: "ops@teloro.io" });

// ---------------------------------------------------------------- events
let eventId = 0;
let quiet = false;
const events: FleetEvent[] = [];
type Listener = (e: FleetEvent) => void;
const listeners = new Set<Listener>();
function emit(e: Omit<FleetEvent, "id" | "at"> & { at?: string }) {
  if (quiet) return;
  const ev: FleetEvent = { id: ++eventId, at: e.at ?? iso(now()), ...e } as FleetEvent;
  events.unshift(ev);
  if (events.length > 1000) events.pop();
  listeners.forEach((l) => l(ev));
  return ev;
}
const pick = <T,>(a: T[]) => a[Math.floor(rand() * a.length)];
// a little history so the pages are not empty on first load
for (let i = 40; i > 0; i--) {
  const d = pick(devices);
  const at = iso(now() - i * 95_000);
  if (d.group === "Pump controllers" && i % 3 === 0) emit({ at, deviceId: d.id, customer: d.customer, name: "alarm.pressure.high", data: `pressure = ${(4.2 + rand() * 0.4).toFixed(2)} bar (limit 4.2)`, level: "warn" });
  else if (i % 7 === 0) emit({ at, deviceId: d.id, customer: d.customer, name: "device.offline", data: "connection lost; buffering locally", level: "warn" });
  else if (i % 7 === 1) emit({ at, deviceId: d.id, customer: d.customer, name: "device.online", data: "reconnected; 6 buffered batches delivered", level: "info" });
  else emit({ at, deviceId: d.id, customer: d.customer, name: "telemetry", data: Object.entries(d.vars).map(([k, v]) => `${k}=${v.num}`).join(" "), level: "info" });
}

// ---------------------------------------------------------------- rules and alerts
let ruleSeq = 4, alertSeq = 0;
const rules: Rule[] = [
  { id: "r1", customer: "nordvik", name: "Pump pressure high", kind: "threshold", variable: "pressure", op: ">", threshold: 4.2, forSeconds: 60, devices: "PMP-*", severity: "warn", enabled: true, createdBy: "ingrid@nordvik.example", createdAt: iso(now() - 30 * DAY), firing: 0 },
  { id: "r2", customer: "alder", name: "Cold room above 6 °C", kind: "threshold", variable: "temperature", op: ">", threshold: 6, forSeconds: 300, devices: "CLD-*", severity: "critical", enabled: true, createdBy: "priya@alder.example", createdAt: iso(now() - 20 * DAY), firing: 0 },
  { id: "r3", customer: "meridian", name: "Device silent 10 min", kind: "offline", threshold: 0, forSeconds: 600, devices: "*", severity: "warn", enabled: true, createdBy: "sam@meridian.example", createdAt: iso(now() - 12 * DAY), firing: 0 },
  { id: "r4", customer: "nordvik", name: "Motor running hot", kind: "threshold", variable: "motor_temp", op: ">=", threshold: 70, forSeconds: 120, devices: "*", severity: "critical", enabled: false, createdBy: "ingrid@nordvik.example", createdAt: iso(now() - 8 * DAY), firing: 0 },
];
const alerts: Alert[] = [];
function fire(r: Rule, d: Device, message: string, value: number | undefined, startedAt: number) {
  alerts.unshift({ id: ++alertSeq, ruleId: r.id, ruleName: r.name, deviceId: d.id, customer: d.customer, severity: r.severity, message, value, state: "firing", startedAt: iso(startedAt) });
}
{
  const pumps = devices.filter((d) => d.customer === "nordvik" && d.group === "Pump controllers");
  const cold = devices.filter((d) => d.customer === "alder" && d.group === "Cold rooms");
  const merOff = devices.filter((d) => d.customer === "meridian" && !d.online);
  fire(rules[0], pumps[0], "pressure 4.38 bar > 4.2 for 1m", 4.38, now() - 14 * 60_000);
  fire(rules[0], pumps[2], "pressure 4.27 bar > 4.2 for 1m", 4.27, now() - 6 * 60_000);
  fire(rules[1], cold[1], "temperature 6.4 °C > 6 for 5m", 6.4, now() - 22 * 60_000);
  merOff.slice(0, 2).forEach((d, i) => fire(rules[2], d, "no data for 10m", undefined, now() - (35 + i * 9) * 60_000));
  alerts[2].ackedBy = "priya@alder.example"; alerts[2].ackedAt = iso(now() - 15 * 60_000);
  for (let i = 0; i < 6; i++) {
    const d = pumps[i % pumps.length];
    alerts.push({ id: ++alertSeq, ruleId: "r1", ruleName: rules[0].name, deviceId: d.id, customer: d.customer, severity: "warn", message: "pressure above 4.2 bar for 1m", value: 4.3, state: "resolved", startedAt: iso(now() - (3 + i) * 3600_000), resolvedAt: iso(now() - (3 + i) * 3600_000 + 9 * 60_000), ackedBy: "control@nordvik.example", ackedAt: iso(now() - (3 + i) * 3600_000 + 4 * 60_000) });
  }
}

// ---------------------------------------------------------------- integrations
type Integ = Integration2 & { deliveriesList: DeliveryRow[] };
let deliverySeq = 5000, integSeq = 3;
const integs: Integ[] = [
  mkInteg({ id: "i1", kind: "webhook", name: "Nordvik SCADA bridge", customer: "nordvik", url: "https://scada.nordvik.example/teloro", events: "alert.*,device.offline", createdBy: "ingrid@nordvik.example" }, 182, 0),
  mkInteg({ id: "i2", kind: "influxdb", name: "Meridian InfluxDB", customer: "meridian", url: "https://influx.meridian.example:8086", org: "meridian", bucket: "teloro", events: "telemetry", createdBy: "sam@meridian.example" }, 14230, 0),
  mkInteg({ id: "i3", kind: "webhook", name: "Alder on-call pager", customer: "alder", url: "https://hooks.alder.example/oncall", events: "alert.fired", createdBy: "priya@alder.example" }, 41, 3),
];
function mkInteg(p: Pick<Integration2, "id" | "kind" | "name" | "customer" | "url" | "events" | "createdBy"> & { org?: string; bucket?: string }, delivered: number, dead: number): Integ {
  const list: DeliveryRow[] = [];
  for (let i = 0; i < 12; i++) {
    const t = now() - i * 140_000;
    const isDead = i >= 4 && i < 4 + dead;
    list.push({ id: ++deliverySeq, event: p.kind === "influxdb" ? "telemetry" : pick(["alert.fired", "alert.resolved", "device.offline"]), status: isDead ? "dead" : "done", attempts: isDead ? 23 : 1, lastCode: isDead ? 502 : p.kind === "influxdb" ? 204 : 200, lastError: isDead ? "bad gateway from receiver for 72h" : undefined, createdAt: iso(t), doneAt: isDead ? undefined : iso(t + 180), nextAt: iso(t) });
  }
  return { ...p, enabled: true, createdAt: iso(now() - 25 * DAY), stats: { pending: 0, delivered24h: delivered, dead, lastOk: iso(now() - 40_000), ...(dead ? { lastError: "HTTP 502 bad gateway", lastErrorAt: iso(now() - 5 * 3600_000) } : {}) }, deliveriesList: list };
}
function deliver(i: Integ, event: string) {
  if (!i.enabled) return;
  const t = now();
  i.deliveriesList.unshift({ id: ++deliverySeq, event, status: "done", attempts: 1, lastCode: i.kind === "influxdb" ? 204 : 200, createdAt: iso(t), doneAt: iso(t + 150), nextAt: iso(t) });
  if (i.deliveriesList.length > 50) i.deliveriesList.pop();
  i.stats.delivered24h++;
  i.stats.lastOk = iso(t);
}

// ---------------------------------------------------------------- licensing and billing
const activations: Activation[] = devices.map((d, i) => {
  const exp = new Date(d.activationExpires).getTime();
  return { tokenId: `${d.id}-t`, deviceId: d.id, customer: d.customer, plan: "standard", issuedAt: iso(exp - 5 * 365 * DAY), expiresAt: iso(exp), issuedBy: i % 2 ? "ops@teloro.io" : "factory", status: "active", daysLeft: 0, lastSeen: d.lastSeen };
});
const plans: Plan[] = [
  { id: "starter", name: "Starter", deviceYearCents: 1800, activationCents: 3900, features: "Telemetry, live events, webhooks, 30-day history" },
  { id: "professional", name: "Professional", deviceYearCents: 3000, activationCents: 3900, features: "Adds InfluxDB link, rules and alerts, OTA campaigns, 1-year history" },
  { id: "enterprise", name: "Enterprise", deviceYearCents: 4800, activationCents: 2900, features: "Adds SSO, audit export, 99.95% uptime SLA, on-prem option" },
];
const subs: Subscription[] = [
  sub("nordvik", "enterprise", 220), sub("meridian", "professional", 160), sub("alder", "professional", 95),
];
function sub(customer: string, plan: string, ageDays: number): Subscription {
  const p = plans.find((x) => x.id === plan)!;
  const start = now() - (ageDays % 365) * DAY;
  return { customer, plan, currency: "USD", deviceYearCents: p.deviceYearCents, activationCents: p.activationCents, periodStart: iso(start), periodEnd: iso(start + 365 * DAY - DAY), status: "active", activeDevices: 0, newActivations: 0, estimateCents: 0 };
}
let invoiceSeq = 1003;
const invoices: Invoice[] = [
  { id: "inv1", number: "TEL-2026-1001", customer: "nordvik", periodStart: iso(now() - 585 * DAY), periodEnd: iso(now() - 221 * DAY), currency: "USD", lines: [{ description: "Device subscription, 40 devices × 1 year", quantity: 40, unitCents: 4800, amountCents: 192000 }, { description: "Activations, 40 × 5-year", quantity: 40, unitCents: 2900, amountCents: 116000 }], totalCents: 308000, status: "paid", createdAt: iso(now() - 220 * DAY), issuedAt: iso(now() - 219 * DAY), dueAt: iso(now() - 189 * DAY), paidAt: iso(now() - 200 * DAY) },
  { id: "inv2", number: "TEL-2026-1002", customer: "meridian", periodStart: iso(now() - 160 * DAY), periodEnd: iso(now() + 204 * DAY), currency: "USD", lines: [{ description: "Device subscription, 39 devices × 1 year", quantity: 39, unitCents: 3000, amountCents: 117000 }, { description: "Activations, 39 × 5-year", quantity: 39, unitCents: 3900, amountCents: 152100 }], totalCents: 269100, status: "issued", createdAt: iso(now() - 159 * DAY), issuedAt: iso(now() - 158 * DAY), dueAt: iso(now() + 12 * DAY) },
  { id: "inv3", number: "TEL-2026-1003", customer: "alder", periodStart: iso(now() - 95 * DAY), periodEnd: iso(now() + 269 * DAY), currency: "USD", lines: [{ description: "Device subscription, 39 devices × 1 year", quantity: 39, unitCents: 3000, amountCents: 117000 }], totalCents: 117000, status: "draft", createdAt: iso(now() - 2 * DAY) },
];

const audit: AuditRow[] = [];
const log = (action: string, target: string, customer = actor.customer) => audit.unshift({ at: iso(now()), actor: actor.email, customer: customer || undefined, action, target });
[
  ["ingrid@nordvik.example", "nordvik", "rule.create", "Pump pressure high"],
  ["sam@meridian.example", "meridian", "integration.create", "Meridian InfluxDB"],
  ["ops@teloro.io", "", "campaign.create", "Pump controllers 2.4.0"],
  ["priya@alder.example", "alder", "alert.ack", "Cold room above 6 °C"],
  ["ops@teloro.io", "", "invoice.issue", "TEL-2026-1002"],
  ["ops@teloro.io", "", "user.login", "ops@teloro.io"],
].forEach(([a, c, act, t], i) => audit.push({ at: iso(now() - (i + 1) * 47 * 60_000), actor: a, customer: c || undefined, action: act, target: t }));
audit.reverse();

// ---------------------------------------------------------------- OTA campaign
type Camp = Campaign & { status: Map<string, string>; startedMs: number };
let campSeq = 1;
const camps: Camp[] = [];
function startCampaign(fw: string, group: string, canary: number, waveSize: number, maxFail: number, by: string, ageMs = 0): Camp {
  const targets = devices.filter((d) => d.group === group);
  const status = new Map(targets.map((d) => [d.id, "pending"]));
  const c: Camp = {
    id: `cmp-${String(campSeq++).padStart(3, "0")}`, firmware: fw, group, state: "running",
    plan: { FirmwareVersion: fw, CanaryPercent: canary, WaveSize: waveSize, MaxFailureRate: maxFail },
    progress: {}, total: targets.length, waves: waveSize ? 1 + Math.ceil(targets.length / waveSize) : 2,
    createdAt: iso(now() - ageMs), createdBy: by, status, startedMs: now() - ageMs,
  };
  camps.unshift(c);
  return c;
}
quiet = true;
startCampaign("2.4.0", "Pump controllers", 5, 0, 0.1, "ops@teloro.io", 50 * 60_000);
for (let i = 0; i < 14; i++) stepCampaigns(); // well into its first full wave
quiet = false;
function stepCampaigns() {
  for (const c of camps) {
    if (c.state !== "running") continue;
    const ids = [...c.status.keys()];
    const canaryN = Math.max(1, Math.round((ids.length * c.plan.CanaryPercent) / 100));
    const canaryDone = ids.slice(0, canaryN).every((id) => ["installed", "rolled_back"].includes(c.status.get(id)!));
    const open = canaryDone ? ids : ids.slice(0, canaryN);
    let moved = 0;
    for (const id of open) {
      const s = c.status.get(id)!;
      if (moved > 4) break;
      const d = byId.get(id)!;
      if (s === "pending" && d.online) { c.status.set(id, "notified"); moved++; emit({ deviceId: id, customer: d.customer, name: "ota.notified", data: `firmware ${c.firmware} available`, level: "info" }); }
      else if (s === "notified" && rand() < 0.6) { c.status.set(id, "downloading"); moved++; }
      else if (s === "downloading" && rand() < 0.5) {
        moved++;
        if (rand() < 0.05) { c.status.set(id, "rolled_back"); emit({ deviceId: id, customer: d.customer, name: "ota.rolled_back", data: `${c.firmware} failed self-test; back on ${d.firmware}`, level: "error" }); }
        else { c.status.set(id, "installed"); d.firmware = c.firmware; emit({ deviceId: id, customer: d.customer, name: "ota.installed", data: `now running ${c.firmware}`, level: "info" }); }
      }
    }
    const vals = [...c.status.values()];
    const failed = vals.filter((v) => v === "rolled_back").length;
    if (failed / c.total > c.plan.MaxFailureRate) { c.state = "paused"; emit({ name: "ota.paused", data: `${c.id} paused: failure rate above ${c.plan.MaxFailureRate * 100}%`, level: "warn" }); }
    if (vals.every((v) => v === "installed" || v === "rolled_back")) c.state = "completed";
  }
}
function campView(c: Camp): Campaign {
  const progress: Record<string, number> = {};
  for (const v of c.status.values()) progress[v] = (progress[v] ?? 0) + 1;
  const { status: _s, startedMs: _m, ...rest } = c;
  return { ...rest, progress };
}

// ---------------------------------------------------------------- live simulation
const base = new Map<string, number>();
for (const d of devices) for (const [k, v] of Object.entries(d.vars)) if (v.num !== undefined) base.set(`${d.id}/${k}`, v.num);
function tick() {
  const t = iso(now());
  for (const d of devices) {
    if (!d.online) { if (rand() < 0.004) { d.online = true; d.lastSeen = t; emit({ deviceId: d.id, customer: d.customer, name: "device.online", data: `reconnected; ${d.outboxPending || 3} buffered batches delivered`, level: "info" }); d.outboxPending = 0; } else d.outboxPending += rand() < 0.3 ? 1 : 0; continue; }
    if (rand() < 0.0015) { d.online = false; emit({ deviceId: d.id, customer: d.customer, name: "device.offline", data: "connection lost; buffering locally", level: "warn" }); continue; }
    if (rand() > 0.35) continue;
    d.lastSeen = t;
    d.uptimeSec += 2;
    d.signalDbm = Math.max(-110, Math.min(-45, d.signalDbm + Math.round((rand() - 0.5) * 4)));
    for (const [k, v] of Object.entries(d.vars)) {
      if (v.num === undefined) continue;
      const b = base.get(`${d.id}/${k}`) ?? v.num;
      const next = k === "total_volume" ? v.num + rand() * 0.4 : b + (rand() - 0.5) * Math.max(0.2, Math.abs(b) * 0.06);
      d.vars[k] = { ...v, num: Math.round(next * 100) / 100, at: t };
    }
    const p = d.vars.pressure?.num;
    if (p !== undefined && p > 4.2 && rand() < 0.15) emit({ deviceId: d.id, customer: d.customer, name: "alarm.pressure.high", data: `pressure = ${p.toFixed(2)} bar (limit 4.2)`, level: "warn" });
    if (rand() < 0.02) emit({ deviceId: d.id, customer: d.customer, name: "telemetry", data: Object.entries(d.vars).map(([k, v]) => `${k}=${v.num}`).join(" "), level: "info" });
  }
  for (const i of integs) if (i.enabled && rand() < (i.kind === "influxdb" ? 0.9 : 0.12)) deliver(i, i.kind === "influxdb" ? "telemetry" : pick(["alert.fired", "device.offline", "alert.resolved"]));
  stepCampaigns();
}
setInterval(tick, 2000);

function series(d: Device, name: string): Point[] {
  const v = d.vars[name];
  if (!v || v.num === undefined) return [];
  const b = base.get(`${d.id}/${name}`) ?? v.num;
  let seed = [...(d.id + name)].reduce((a, c) => a + c.charCodeAt(0), 0);
  const r = () => ((seed = (seed * 9301 + 49297) % 233280) / 233280);
  const out: Point[] = [];
  const end = new Date(v.at).getTime();
  for (let i = 60; i > 0; i--) {
    const val = name === "total_volume" ? v.num - i * 0.25 : b + Math.sin(i / 9) * Math.abs(b) * 0.04 + (r() - 0.5) * Math.abs(b) * 0.05;
    out.push({ t: iso(end - i * 60_000), v: Math.round(val * 100) / 100 });
  }
  out.push({ t: v.at, v: v.num });
  return out;
}

// ---------------------------------------------------------------- request handling
class HttpErr extends Error { constructor(public status: number, msg: string) { super(msg); } }
const rank: Record<Role, number> = { viewer: 1, operator: 2, admin: 3 };
function requirement(method: string, p: string): [Role, boolean] {
  const read = method === "GET";
  if (!read && (p === "/api/devices" || (method === "DELETE" && p.startsWith("/api/devices/")))) return ["admin", false];
  if (p.startsWith("/api/customers")) return [read ? "viewer" : "admin", true];
  if (p.startsWith("/api/firmware") || p.startsWith("/api/campaigns")) return [read ? "viewer" : "operator", true];
  if (p === "/api/licenses/issue") return ["admin", true];
  if ((p.startsWith("/api/billing/") && !read) || p.startsWith("/api/invoices/")) return ["admin", true];
  if (p.startsWith("/api/billing") || p.startsWith("/api/users") || p.startsWith("/api/audit") || p.endsWith("/revoke")) return ["admin", false];
  if (p.startsWith("/api/integrations") && !read && !p.endsWith("/test")) return ["admin", false];
  if (read) return ["viewer", false];
  return ["operator", false];
}
const mine = <T extends { customer?: string }>(xs: T[]) => (actor.customer ? xs.filter((x) => x.customer === actor.customer) : xs);
const owned = (customer: string) => { if (actor.customer && customer !== actor.customer) throw new HttpErr(404, "not found"); };
const custName = (id: string) => customers.find((c) => c.id === id)?.name ?? id;
const me = (): Me => ({ user: actor, customer: actor.customer ? customers.find((c) => c.id === actor.customer) : undefined, canIssue: true });

function overview() {
  const ds = mine(devices);
  const count = (f: (d: Device) => string) => ds.reduce<Record<string, number>>((m, d) => ((m[f(d)] = (m[f(d)] ?? 0) + 1), m), {});
  const evs = mine(events);
  return {
    devices: ds.length, online: ds.filter((d) => d.online).length, offline: ds.filter((d) => !d.online).length,
    alerts24h: evs.filter((e) => e.level !== "info").length, events24h: evs.length,
    bufferedBatches: ds.reduce((n, d) => n + d.outboxPending, 0),
    byFirmware: count((d) => `${d.group} ${d.firmware}`), byGroup: count((d) => d.group), byCustomer: count((d) => d.customer),
    activationsExpiring90d: ds.filter((d) => new Date(d.activationExpires).getTime() - now() < 90 * DAY).length,
    activeCampaigns: actor.customer ? 0 : camps.filter((c) => c.state === "running" || c.state === "paused").length,
    groups: [...new Set(ds.map((d) => d.group))].sort(), customers: [...new Set(ds.map((d) => d.customer))].sort(),
  };
}

function licenses() {
  const list = mine(activations).map((a) => {
    const left = Math.floor((new Date(a.expiresAt).getTime() - now()) / DAY);
    const status: Activation["status"] = a.revokedAt ? "revoked" : left < 0 ? "expired" : left < 90 ? "expiring" : "active";
    return { ...a, daysLeft: left, status, lastSeen: byId.get(a.deviceId)?.lastSeen };
  });
  const n = (s: string) => list.filter((a) => a.status === s).length;
  return { activations: list, summary: { active: n("active") + n("expiring"), expiring90d: n("expiring"), expired: n("expired"), revoked: n("revoked") } };
}

function subView(s: Subscription): Subscription {
  const ds = devices.filter((d) => d.customer === s.customer);
  const start = new Date(s.periodStart).getTime();
  const fresh = activations.filter((a) => a.customer === s.customer && new Date(a.issuedAt).getTime() >= start).length;
  return { ...s, activeDevices: ds.length, newActivations: fresh, estimateCents: ds.length * s.deviceYearCents + fresh * s.activationCents };
}

type Body = Record<string, unknown>;
function handle(method: string, url: URL, body: Body): unknown {
  const p = url.pathname;
  if (p === "/api/auth/login") {
    const u = users.find((x) => x.email.toLowerCase() === String(body.email ?? "").toLowerCase());
    if (!u || !body.password) throw new HttpErr(401, "wrong email or password");
    if (u.disabled) throw new HttpErr(401, "this account is disabled");
    actor = u; signedIn = true; u.lastLogin = iso(now()); log("user.login", u.email);
    return { ok: true };
  }
  if (!signedIn) throw new HttpErr(401, "sign in required");
  if (p === "/api/auth/me") return me();
  if (p === "/api/auth/logout") { signedIn = false; return { ok: true }; }
  const [min, platform] = requirement(method, p);
  if (platform && actor.customer) throw new HttpErr(403, "only the Teloro platform team can do this");
  if (rank[actor.role] < rank[min]) throw new HttpErr(403, `your role (${actor.role}) cannot do this; ${min} or higher is needed`);
  const seg = p.split("/").slice(2); // after /api/
  const q = url.searchParams;
  const key = `${method} ${seg[0]}`;

  switch (key) {
    case "GET overview": return overview();
    case "GET devices": {
      if (seg[1]) {
        const d = byId.get(seg[1]);
        if (!d || (actor.customer && d.customer !== actor.customer)) throw new HttpErr(404, "device not found");
        if (seg[2] === "series") return series(d, decodeURIComponent(seg[3]));
        if (seg[2] === "events") return events.filter((e) => e.deviceId === d.id).slice(0, +(q.get("limit") ?? 50));
        return d;
      }
      const term = (q.get("q") ?? "").toLowerCase(), group = q.get("group"), cust = q.get("customer"), status = q.get("status");
      return mine(devices).filter((d) =>
        (!term || [d.id, d.name, d.site, ...d.tags].some((s) => s.toLowerCase().includes(term))) &&
        (!group || d.group === group) && (!cust || d.customer === cust) &&
        (!status || (status === "online") === d.online));
    }
    case "POST devices": {
      if (!seg[1]) {
        const id = String(body.id ?? "").trim();
        if (!/^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$/.test(id)) throw new HttpErr(400, "device ID: 1-64 letters, digits, '-', '_', '.' or ':', starting with a letter or digit");
        const customer = actor.customer || String(body.customer ?? "");
        if (!customers.some((c) => c.id === customer)) throw new HttpErr(400, "choose a customer");
        if (byId.has(id)) throw new HttpErr(409, "a device with this ID is already in the fleet");
        const years = Number(body.years) || 5;
        const exp = iso(now() + years * 365 * DAY);
        const nd: Device = {
          id, name: String(body.name || id), customer, group: String(body.group ?? ""), site: String(body.site ?? ""), tags: [],
          board: String(body.board || "ESP32-S3"), firmware: "", online: false, lastSeen: iso(now()), signalDbm: 0, uptimeSec: 0,
          outboxPending: 0, activationExpires: exp, lat: 0, lon: 0, vars: {}, functions: ["reboot", "identify"],
        };
        devices.push(nd); devices.sort((a, b) => a.id.localeCompare(b.id)); byId.set(id, nd);
        activations.push({ tokenId: `${id}-t${now()}`, deviceId: id, customer, plan: "standard", issuedAt: iso(now()), expiresAt: exp, issuedBy: actor.email, status: "active", daysLeft: 0 });
        emit({ deviceId: id, customer, name: "device.added", data: `added by ${actor.email}; waiting for first connection`, level: "info" });
        log("device.add", id, customer);
        const token = "eyJrIjoiZGV2aWNlIiwic3ViIjoi" + btoa(id).replace(/=+$/, "") + ".preview-only-token-" + Math.floor(rand() * 1e9).toString(36);
        return { id, name: nd.name, customer, group: nd.group, site: nd.site, board: nd.board, token, tokenId: `${id}-t`, expiresAt: exp };
      }
      const d = byId.get(seg[1]);
      if (!d) throw new HttpErr(404, "device not found");
      owned(d.customer);
      if (!d.online) throw new HttpErr(409, `${d.id} is offline; the call was not delivered`);
      emit({ deviceId: d.id, customer: d.customer, name: `function.${seg[3]}`, data: `called by ${actor.email}; device returned 0`, level: "info" });
      log("device.function", `${d.id} ${seg[3]}`, d.customer);
      return { result: 0 };
    }
    case "DELETE devices": {
      const d = byId.get(decodeURIComponent(seg[1]));
      if (!d || (actor.customer && d.customer !== actor.customer)) throw new HttpErr(404, "device not found");
      devices.splice(devices.indexOf(d), 1); byId.delete(d.id);
      let revoked = 0;
      for (const a of activations) if (a.deviceId === d.id && !a.revokedAt) { a.revokedAt = iso(now()); a.revokedBy = actor.email; revoked++; }
      for (const c of camps) c.status.delete(d.id);
      emit({ deviceId: d.id, customer: d.customer, name: "device.removed", data: `removed by ${actor.email}; activation revoked`, level: "warn" });
      log("device.remove", d.id, d.customer);
      return { ok: true, revoked };
    }
    case "GET events": return mine(events).slice(0, +(q.get("limit") ?? 100));
    case "GET firmware": return firmware;
    case "POST firmware": {
      if (!body.version || !body.group) throw new HttpErr(400, "version and group are required");
      const f: Firmware = { version: String(body.version), group: String(body.group), notes: String(body.notes ?? ""), sizeBytes: 640_000 + Math.floor(rand() * 90_000), sha256: Array.from({ length: 64 }, () => "0123456789abcdef"[Math.floor(rand() * 16)]).join(""), uploadedAt: iso(now()), uploadedBy: actor.email };
      firmware.push(f); log("firmware.upload", `${f.group} ${f.version}`);
      return f;
    }
    case "GET campaigns": return camps.map(campView);
    case "POST campaigns": {
      if (seg[1]) {
        const c = camps.find((x) => x.id === seg[1]);
        if (!c) throw new HttpErr(404, "campaign not found");
        const a = seg[2];
        if (a === "pause" && c.state === "running") c.state = "paused";
        else if (a === "resume" && c.state === "paused") c.state = "running";
        else if (a === "abort" && (c.state === "running" || c.state === "paused")) c.state = "aborted";
        else throw new HttpErr(409, `cannot ${a} a ${c.state} campaign`);
        log(`campaign.${a}`, c.id);
        return campView(c);
      }
      if (camps.some((c) => c.group === body.group && (c.state === "running" || c.state === "paused"))) throw new HttpErr(409, `${body.group} already has a campaign in progress`);
      if (!firmware.some((f) => f.version === body.firmware && f.group === body.group)) throw new HttpErr(400, "choose firmware uploaded for that group");
      const c = startCampaign(String(body.firmware), String(body.group), Number(body.canaryPercent) || 5, Number(body.waveSize) || 0, Number(body.maxFailureRate) || 0.1, actor.email);
      log("campaign.create", `${c.group} ${c.firmware}`);
      return campView(c);
    }
    case "GET alerts": {
      const st = q.get("state");
      return mine(alerts).filter((a) => !st || a.state === st);
    }
    case "POST alerts": {
      const a = alerts.find((x) => x.id === +seg[1]);
      if (!a) throw new HttpErr(404, "alert not found");
      owned(a.customer);
      a.ackedBy = actor.email; a.ackedAt = iso(now()); log("alert.ack", a.ruleName, a.customer);
      return a;
    }
    case "GET rules": return mine(rules).map((r) => ({ ...r, firing: alerts.filter((a) => a.ruleId === r.id && a.state === "firing").length }));
    case "POST rules": {
      if (seg[1]) {
        const r = rules.find((x) => x.id === seg[1]);
        if (!r) throw new HttpErr(404, "rule not found");
        owned(r.customer);
        r.enabled = seg[2] === "enable"; log(`rule.${seg[2]}`, r.name, r.customer);
        if (!r.enabled) alerts.filter((a) => a.ruleId === r.id && a.state === "firing").forEach((a) => { a.state = "resolved"; a.resolvedAt = iso(now()); });
        return r;
      }
      const customer = actor.customer || String(body.customer ?? "");
      if (!customer) throw new HttpErr(400, "choose a customer");
      if (!body.name) throw new HttpErr(400, "name is required");
      const r: Rule = { id: `r${++ruleSeq}`, customer, name: String(body.name), kind: body.kind === "offline" ? "offline" : "threshold", variable: body.variable as string | undefined, op: body.op as string | undefined, threshold: Number(body.threshold ?? 0), forSeconds: Number(body.forSeconds ?? 0), devices: String(body.devices || "*"), severity: (body.severity as Rule["severity"]) ?? "warn", enabled: true, createdBy: actor.email, createdAt: iso(now()), firing: 0 };
      rules.push(r); log("rule.create", r.name, customer);
      return r;
    }
    case "DELETE rules": {
      const i = rules.findIndex((x) => x.id === seg[1]);
      if (i < 0) throw new HttpErr(404, "rule not found");
      owned(rules[i].customer);
      log("rule.delete", rules[i].name, rules[i].customer);
      for (let j = alerts.length - 1; j >= 0; j--) if (alerts[j].ruleId === seg[1]) alerts.splice(j, 1);
      rules.splice(i, 1);
      return { ok: true };
    }
    case "GET integrations": {
      if (seg[1]) { const i = integs.find((x) => x.id === seg[1]); if (!i) throw new HttpErr(404, "not found"); owned(i.customer); return i.deliveriesList; }
      return mine(integs).map(({ deliveriesList: _d, ...i }) => i);
    }
    case "POST integrations": {
      if (seg[1]) {
        const i = integs.find((x) => x.id === seg[1]);
        if (!i) throw new HttpErr(404, "not found");
        owned(i.customer);
        const a = seg[2];
        if (a === "test") deliver(i, "test");
        else if (a === "retry") { i.deliveriesList.forEach((d) => { if (d.status === "dead") { d.status = "done"; d.attempts++; d.lastCode = 200; d.lastError = undefined; d.doneAt = iso(now()); } }); i.stats.delivered24h += i.stats.dead; i.stats.dead = 0; }
        else if (a === "enable" || a === "disable") i.enabled = a === "enable";
        log(`integration.${a}`, i.name, i.customer);
        return { ok: true };
      }
      const customer = actor.customer || String(body.customer ?? "");
      if (!customer) throw new HttpErr(400, "choose a customer");
      if (!body.name || !body.url) throw new HttpErr(400, "name and URL are required");
      if (!/^https?:\/\//.test(String(body.url))) throw new HttpErr(400, "URL must start with https://");
      const kind = body.kind === "influxdb" ? "influxdb" : "webhook";
      const i: Integ = { id: `i${++integSeq}`, kind, name: String(body.name), customer, url: String(body.url), events: String(body.events || (kind === "influxdb" ? "telemetry" : "*")), org: body.org as string | undefined, bucket: body.bucket as string | undefined, enabled: true, createdBy: actor.email, createdAt: iso(now()), stats: { pending: 0, delivered24h: 0, dead: 0 }, deliveriesList: [] };
      integs.push(i); log("integration.create", i.name, customer);
      const { deliveriesList: _d, ...view } = i;
      return { integration: view, signingSecret: kind === "webhook" ? "whsec_" + Array.from({ length: 32 }, () => "abcdefghjkmnpqrstuvwxyz23456789"[Math.floor(rand() * 31)]).join("") : "" };
    }
    case "DELETE integrations": {
      const i = integs.findIndex((x) => x.id === seg[1]);
      if (i < 0) throw new HttpErr(404, "not found");
      owned(integs[i].customer);
      log("integration.delete", integs[i].name, integs[i].customer);
      integs.splice(i, 1);
      return { ok: true };
    }
    case "GET customers": return customers.map((c) => ({ ...c, users: users.filter((u) => u.customer === c.id).length, devices: devices.filter((d) => d.customer === c.id).length }));
    case "POST customers": {
      if (seg[1]) {
        const c = customers.find((x) => x.id === seg[1]);
        if (!c) throw new HttpErr(404, "customer not found");
        c.status = seg[2] === "suspend" ? "suspended" : "active"; log(`customer.${seg[2]}`, c.name, c.id);
        return c;
      }
      const id = String(body.id ?? "").trim().toLowerCase();
      if (!/^[a-z0-9-]{2,32}$/.test(id)) throw new HttpErr(400, "id must be 2-32 lowercase letters, digits or dashes");
      if (customers.some((c) => c.id === id)) throw new HttpErr(409, `customer ${id} already exists`);
      const c: Customer = { id, name: String(body.name || id), contact: String(body.contact ?? ""), status: "active", createdAt: iso(now()), users: 0, devices: 0 };
      customers.push(c); subs.push(sub(id, String(body.plan || "professional"), 0)); log("customer.create", c.name, id);
      return c;
    }
    case "GET users": return mine(users);
    case "POST users": {
      if (seg[1]) {
        const u = users.find((x) => x.id === seg[1]);
        if (!u) throw new HttpErr(404, "user not found");
        owned(u.customer);
        if (u.id === actor.id && (body.disabled || body.role !== "admin")) throw new HttpErr(400, "you cannot demote or disable yourself");
        u.role = body.role as Role; u.disabled = !!body.disabled; log("user.update", `${u.email} ${u.role}${u.disabled ? " disabled" : ""}`, u.customer);
        return u;
      }
      const email = String(body.email ?? "").trim();
      if (!/^[^@\s]+@[^@\s]+$/.test(email)) throw new HttpErr(400, "enter a valid email");
      if (users.some((u) => u.email.toLowerCase() === email.toLowerCase())) throw new HttpErr(409, `${email} already has an account`);
      if (String(body.password ?? "").length < 12) throw new HttpErr(400, "password must be at least 12 characters");
      const u: User = { id: `u${users.length + 1}`, email, name: String(body.name ?? ""), role: (body.role as Role) ?? "viewer", customer: actor.customer || String(body.customer ?? ""), disabled: false, createdAt: iso(now()) };
      users.push(u); log("user.create", `${u.email} ${u.role}`, u.customer);
      return u;
    }
    case "GET audit": return mine(audit).slice(0, 200);
    case "GET licenses": return licenses();
    case "POST licenses": {
      if (seg[1] === "issue") {
        const customer = String(body.customer ?? ""), prefix = String(body.prefix ?? "").toUpperCase();
        const count = Math.min(500, Math.max(1, Number(body.count) || 0)), years = Number(body.years) || 5;
        if (!customer || !prefix) throw new HttpErr(400, "customer and prefix are required");
        const have = activations.filter((a) => a.deviceId.startsWith(prefix + "-")).length;
        const rows = ["device_id,token"];
        for (let i = 1; i <= count; i++) {
          const id = `${prefix}-${String(have + i).padStart(4, "0")}`;
          activations.push({ tokenId: `${id}-t`, deviceId: id, customer, plan: String(body.plan || "standard"), issuedAt: iso(now()), expiresAt: iso(now() + years * 365 * DAY), issuedBy: actor.email, status: "active", daysLeft: 0 });
          rows.push(`${id},preview-token-${id}`);
        }
        log("license.issue", `${count} × ${prefix} for ${custName(customer)}`, customer);
        return { __csv: rows.join("\n") + "\n" };
      }
      const a = activations.find((x) => x.tokenId === decodeURIComponent(seg[1]));
      if (!a) throw new HttpErr(404, "activation not found");
      owned(a.customer);
      if (a.revokedAt) throw new HttpErr(409, "already revoked");
      a.revokedAt = iso(now()); a.revokedBy = actor.email; log("license.revoke", a.deviceId, a.customer);
      const d = byId.get(a.deviceId);
      if (d?.online) { d.online = false; emit({ deviceId: d.id, customer: d.customer, name: "device.revoked", data: "activation revoked; connection closed", level: "error" }); }
      return { ok: true };
    }
    case "GET billing": {
      const inv = mine(invoices);
      if (actor.customer) { const s = subs.find((x) => x.customer === actor.customer); return { plans, subscription: s && subView(s), invoices: inv }; }
      return { plans, subscriptions: subs.map(subView), invoices: inv };
    }
    case "POST billing": {
      const customer = seg[1];
      const s = subs.find((x) => x.customer === customer);
      if (seg[2] === "subscription") {
        const pl = plans.find((x) => x.id === body.plan);
        if (!pl) throw new HttpErr(400, "unknown plan");
        const next = { ...(s ?? sub(customer, pl.id, 0)), plan: pl.id, deviceYearCents: Number(body.deviceYearCents) || pl.deviceYearCents, activationCents: Number(body.activationCents) || pl.activationCents };
        if (s) Object.assign(s, next); else subs.push(next);
        log("subscription.update", `${custName(customer)} ${pl.name}`, customer);
        return next;
      }
      if (!s) throw new HttpErr(400, "customer has no subscription");
      const v = subView(s);
      if (invoices.some((i) => i.customer === customer && i.periodStart === s.periodStart && i.status !== "void")) throw new HttpErr(409, "an invoice already exists for this term; void it first");
      const lines = [{ description: `Device subscription, ${v.activeDevices} devices × 1 year`, quantity: v.activeDevices, unitCents: s.deviceYearCents, amountCents: v.activeDevices * s.deviceYearCents }];
      if (v.newActivations) lines.push({ description: `Activations, ${v.newActivations} × 5-year`, quantity: v.newActivations, unitCents: s.activationCents, amountCents: v.newActivations * s.activationCents });
      const inv: Invoice = { id: `inv${++invoiceSeq}`, number: `TEL-${new Date().getFullYear()}-${invoiceSeq}`, customer, periodStart: s.periodStart, periodEnd: s.periodEnd, currency: s.currency, lines, totalCents: lines.reduce((n, l) => n + l.amountCents, 0), status: "draft", createdAt: iso(now()) };
      invoices.unshift(inv); log("invoice.create", inv.number, customer);
      return inv;
    }
    case "POST invoices": {
      const inv = invoices.find((x) => x.id === seg[1]);
      if (!inv) throw new HttpErr(404, "invoice not found");
      const a = seg[2], t = iso(now());
      if (a === "issue" && inv.status === "draft") { inv.status = "issued"; inv.issuedAt = t; inv.dueAt = iso(now() + 30 * DAY); }
      else if (a === "pay" && inv.status === "issued") { inv.status = "paid"; inv.paidAt = t; }
      else if (a === "void" && (inv.status === "draft" || inv.status === "issued")) inv.status = "void";
      else throw new HttpErr(409, `cannot ${a} a ${inv.status} invoice`);
      log(`invoice.${a}`, inv.number, inv.customer);
      return inv;
    }
  }
  throw new HttpErr(404, `no preview data for ${method} ${p}`);
}

// ---------------------------------------------------------------- install
export const previewUsers = users;
export function actAs(id: string) {
  const u = users.find((x) => x.id === id);
  if (u) { actor = u; signedIn = true; }
}
export const currentActor = () => (signedIn ? actor.id : "");

export function install() {
  const real = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const raw = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const url = new URL(raw, "http://preview.local");
    if (!url.pathname.startsWith("/api/")) return real(input, init);
    const method = (init?.method ?? "GET").toUpperCase();
    let body: Body = {};
    try { body = init?.body ? JSON.parse(String(init.body)) : {}; } catch { /* not JSON */ }
    await new Promise((r) => setTimeout(r, 60 + rand() * 120));
    try {
      const out = handle(method, url, body);
      if (out && typeof out === "object" && "__csv" in out) {
        return new Response(String((out as { __csv: string }).__csv), { status: 200, headers: { "Content-Type": "text/csv", "Content-Disposition": 'attachment; filename="activations.csv"' } });
      }
      return new Response(JSON.stringify(out), { status: 200, headers: { "Content-Type": "application/json" } });
    } catch (e) {
      const err = e instanceof HttpErr ? e : new HttpErr(500, String(e));
      return new Response(JSON.stringify({ error: err.message }), { status: err.status, headers: { "Content-Type": "application/json" } });
    }
  };

  class PreviewEventSource extends EventTarget {
    onopen: ((e: Event) => void) | null = null;
    onerror: ((e: Event) => void) | null = null;
    private l: Listener;
    constructor(_url: string) {
      super();
      this.l = (ev) => { if (signedIn && (!actor.customer || ev.customer === actor.customer)) this.dispatchEvent(new MessageEvent("device", { data: JSON.stringify(ev) })); };
      listeners.add(this.l);
      setTimeout(() => this.onopen?.(new Event("open")), 200);
    }
    close() { listeners.delete(this.l); }
  }
  (window as unknown as { EventSource: unknown }).EventSource = PreviewEventSource;
  // Confirmation prompts are not available inside the preview frame.
  window.confirm = () => true;
}
