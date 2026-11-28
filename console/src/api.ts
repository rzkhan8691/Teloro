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

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: init?.body ? { "Content-Type": "application/json" } : undefined,
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error ?? `HTTP ${res.status}`);
  return body as T;
}

export const post = <T,>(path: string, data?: unknown) =>
  api<T>(path, { method: "POST", body: data === undefined ? undefined : JSON.stringify(data) });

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
export function useEventStream(onEvent: (e: FleetEvent) => void) {
  const cb = useRef(onEvent);
  cb.current = onEvent;
  const [connected, setConnected] = useState(false);
  useEffect(() => {
    const es = new EventSource("/api/stream");
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);
    es.addEventListener("device", (m) => cb.current(JSON.parse((m as MessageEvent).data)));
    return () => es.close();
  }, []);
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
