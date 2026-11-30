import { useEffect, useRef, useState } from "react";

export type Value = { num?: number; bool?: boolean; text?: string; unit?: string; at: string };
export type Device = {
  id: string; name: string; customer: string; group: string; site: string; tags: string[];
  board: string; firmware: string; online: boolean; lastSeen: string; signalDbm: number;
  uptimeSec: number; outboxPending: number; activationExpires: string; lat: number; lon: number;
  vars: Record<string, Value>; functions: string[];
};
export type FleetEvent = {
  id: number; at: string; deviceId?: string; customer?: string; name: string; data: string;
  level: "info" | "warn" | "error";
};
export type Point = { t: string; v: number };
export type Overview = {
  devices: number; online: number; offline: number; alerts24h: number; events24h: number;
  bufferedBatches: number; byFirmware: Record<string, number>; byGroup: Record<string, number>;
  byCustomer: Record<string, number>; activationsExpiring90d: number; activeCampaigns: number;
  groups: string[]; customers: string[];
};
export type Firmware = {
  version: string; group: string; notes: string; sizeBytes: number; sha256: string;
  uploadedAt: string; uploadedBy: string;
};
export type Campaign = {
  id: string; firmware: string; group: string; state: "running" | "paused" | "aborted" | "completed";
  plan: { FirmwareVersion: string; CanaryPercent: number; WaveSize: number; MaxFailureRate: number };
  progress: Record<string, number>; total: number; waves: number; createdAt: string; createdBy: string;
};
export type Delivery = { at: string; ok: boolean; status: string; attempts: number; event: string };
export type Integration = {
  id: string; kind: "webhook" | "influxdb"; name: string; customer: string; url: string; events: string;
  bucket?: string; org?: string; enabled: boolean; createdAt: string; deliveries: Delivery[] | null;
};
export type LicenseRow = {
  deviceId: string; name: string; customer: string; expires: string; daysLeft: number;
  status: "active" | "expiring" | "expired";
};
export type AuditEntry = { at: string; actor: string; action: string; target: string };

export class ApiError extends Error {
  constructor(message: string, public status: number) { super(message); }
}

/** Fired when the session has expired so the app can show the sign-in page. */
export const SIGNED_OUT = "teloro:signed-out";

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = { "X-Teloro-Console": "1" };
  if (init?.body) headers["Content-Type"] = "application/json";
  const res = await fetch(path, { ...init, headers, credentials: "same-origin" });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    if (res.status === 401 && path !== "/api/auth/login" && path !== "/api/auth/me") window.dispatchEvent(new Event(SIGNED_OUT));
    throw new ApiError(body.error ?? `HTTP ${res.status}`, res.status);
  }
  return body as T;
}

export const post = <T,>(path: string, data?: unknown) =>
  api<T>(path, { method: "POST", body: data === undefined ? undefined : JSON.stringify(data) });
export const del = <T,>(path: string) => api<T>(path, { method: "DELETE" });

// ---- accounts ----
export type Role = "admin" | "operator" | "viewer";
export type User = {
  id: string; email: string; name: string; role: Role; customer: string; disabled: boolean;
  createdAt: string; lastLogin?: string;
};
export type Customer = { id: string; name: string; contact: string; status: "active" | "suspended"; createdAt: string; users: number; devices: number };
export type Me = { user: User; customer?: Customer; canIssue: boolean; demo?: boolean };

const rank: Record<Role, number> = { viewer: 1, operator: 2, admin: 3 };
export const atLeast = (me: Me | null, r: Role) => !!me && rank[me.user.role] >= rank[r];
export const isPlatform = (me: Me | null) => !!me && me.user.customer === "";

// ---- integrations ----
export type IntegrationStats = { pending: number; delivered24h: number; dead: number; lastOk?: string; lastError?: string; lastErrorAt?: string };
export type Integration2 = {
  id: string; kind: "webhook" | "influxdb"; name: string; customer: string; url: string; events: string;
  org?: string; bucket?: string; enabled: boolean; createdBy: string; createdAt: string; stats: IntegrationStats;
};
export type DeliveryRow = { id: number; event: string; status: "pending" | "done" | "dead"; attempts: number; lastCode: number; lastError?: string; createdAt: string; doneAt?: string; nextAt: string };

// ---- rules and alerts ----
export type Rule = {
  id: string; customer: string; name: string; kind: "threshold" | "offline"; variable?: string; op?: string;
  threshold: number; forSeconds: number; devices: string; severity: "info" | "warn" | "critical";
  enabled: boolean; createdBy: string; createdAt: string; firing: number;
};
export type Alert = {
  id: number; ruleId: string; ruleName: string; deviceId: string; customer: string; severity: Rule["severity"];
  message: string; value?: number; state: "firing" | "resolved"; startedAt: string; resolvedAt?: string; ackedBy?: string; ackedAt?: string;
};

// ---- licensing and billing ----
export type Activation = {
  tokenId: string; deviceId: string; customer: string; plan: string; issuedAt: string; expiresAt: string; issuedBy: string;
  revokedAt?: string; revokedBy?: string; status: "active" | "expiring" | "expired" | "revoked"; daysLeft: number; lastSeen?: string;
};
export type Licenses = { activations: Activation[]; summary: { active: number; expiring90d: number; expired: number; revoked: number } };
export type Plan = { id: string; name: string; deviceYearCents: number; activationCents: number; features: string };
export type Subscription = {
  customer: string; plan: string; currency: string; deviceYearCents: number; activationCents: number;
  periodStart: string; periodEnd: string; status: string; activeDevices: number; newActivations: number; estimateCents: number;
};
export type InvoiceLine = { description: string; quantity: number; unitCents: number; amountCents: number };
export type Invoice = {
  id: string; number: string; customer: string; periodStart: string; periodEnd: string; currency: string; lines: InvoiceLine[];
  totalCents: number; status: "draft" | "issued" | "paid" | "void"; createdAt: string; issuedAt?: string; dueAt?: string; paidAt?: string;
};
export type Billing = { plans: Plan[]; subscription?: Subscription; subscriptions?: Subscription[]; invoices: Invoice[] };
export type AuditRow = { at: string; actor: string; customer?: string; action: string; target: string };

export function money(cents: number, currency = "USD") {
  return (cents / 100).toLocaleString(undefined, { style: "currency", currency });
}
export const fmtDate = (iso?: string) => (iso ? new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "–");

/** Polls a GET endpoint; returns data, error and a manual refresh. */
export function usePoll<T>(path: string | null, everyMs = 5000) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    if (!path) return;
    let alive = true;
    const load = () =>
      api<T>(path)
        .then((d) => alive && (setData(d), setError(null)))
        .catch((e) => alive && setError(String(e.message ?? e)));
    load();
    const t = setInterval(load, everyMs);
    return () => { alive = false; clearInterval(t); };
  }, [path, everyMs, tick]);
  return { data, error, refresh: () => setTick((n) => n + 1) };
}

/** Subscribes to the live event stream (Server-Sent Events). */
export function useEventStream(onEvent: ((e: FleetEvent) => void) | null) {
  const cb = useRef(onEvent);
  cb.current = onEvent;
  const [connected, setConnected] = useState(false);
  const enabled = onEvent !== null;
  useEffect(() => {
    if (!enabled) return;
    const es = new EventSource("/api/stream");
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);
    es.addEventListener("device", (m) => cb.current?.(JSON.parse((m as MessageEvent).data)));
    return () => es.close();
  }, [enabled]);
  return connected;
}

export function ago(iso: string): string {
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export function fmtValue(v: Value | undefined): string {
  if (!v) return "–";
  if (v.num !== undefined) return `${v.num.toLocaleString(undefined, { maximumFractionDigits: 2 })}${v.unit ? " " + v.unit : ""}`;
  if (v.bool !== undefined) return v.bool ? "true" : "false";
  return v.text ?? "–";
}

export function fmtUptime(sec: number): string {
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  return d ? `${d}d ${h}h` : h ? `${h}h ${m}m` : `${m}m`;
}
