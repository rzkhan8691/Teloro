import { FormEvent, useState } from "react";
import { Link } from "react-router-dom";
import { Customer, Overview, del, fmtDate, isPlatform, post, usePoll } from "../api";
import { useSession } from "../session";
import { ConfirmDialog, Dialog } from "./ui";

type Added = { id: string; name: string; customer: string; token?: string; expiresAt: string; note?: string };
const blank = { id: "", name: "", customer: "", group: "", site: "", board: "", years: 5 };

/** Registers a device and shows its activation token once. */
export function AddDeviceDialog({ onClose, onAdded }: { onClose: () => void; onAdded?: () => void }) {
  const { me } = useSession();
  const platform = isPlatform(me) && !me?.demo;
  const { data: o } = usePoll<Overview>("/api/overview", 60000);
  const { data: customers } = usePoll<Customer[]>(platform ? "/api/customers" : null, 60000);
  const [form, setForm] = useState(blank);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [added, setAdded] = useState<Added | null>(null);
  const [copied, setCopied] = useState(false);
  const set = (k: keyof typeof blank) => (e: { target: { value: string } }) => setForm({ ...form, [k]: k === "years" ? +e.target.value : e.target.value });

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true); setErr(null);
    try {
      const a = await post<Added>("/api/devices", form);
      setAdded(a); setCopied(false);
      onAdded?.();
    } catch (x) {
      setErr((x as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const copy = async () => {
    try { await navigator.clipboard.writeText(added?.token ?? ""); setCopied(true); } catch { setCopied(false); }
  };

  if (added) {
    return (
      <Dialog title={`${added.id} added`} onClose={onClose} wide>
        <div className="dialog-body">
          {added.token ? (
            <>
              <p>Store this activation token on the device; the SDK sends it when it connects (the <code>token</code> setting). It is shown only once and is valid until {fmtDate(added.expiresAt)}.</p>
              <textarea className="token" readOnly rows={4} value={added.token} onFocus={(e) => e.target.select()} />
              <div className="row-gap">
                <button className="btn" onClick={copy}>{copied ? "Copied" : "Copy token"}</button>
                <span className="muted small">The device shows as offline until it first connects.</span>
              </div>
            </>
          ) : (
            <p>{added.note ?? "The device is registered."}</p>
          )}
        </div>
        <div className="row-gap end">
          <button className="btn" onClick={() => { setAdded(null); setForm({ ...blank, customer: form.customer, group: form.group, site: form.site }); }}>Add another</button>
          <Link className="btn primary" to={`/devices/${encodeURIComponent(added.id)}`} onClick={onClose}>Open device</Link>
        </div>
      </Dialog>
    );
  }

  const customerOptions = customers?.map((c) => ({ id: c.id, name: c.name })) ?? (o?.customers ?? []).map((c) => ({ id: c, name: c }));
  return (
    <Dialog title="Add device" onClose={onClose} wide>
      <form className="form" onSubmit={submit}>
        <p className="muted dialog-body">Registers the device and issues its 5-year activation. Works with any board that runs the Teloro SDK.</p>
        <div className="form-row">
          <label>Device ID<input required value={form.id} onChange={set("id")} placeholder="e.g. PUMP-0042" pattern="[A-Za-z0-9][A-Za-z0-9_.:\-]{0,63}" title="Letters, digits, - _ . or :" /></label>
          <label>Name<input value={form.name} onChange={set("name")} placeholder="e.g. North station pump 2" /></label>
          {platform || me?.demo ? (
            <label>Customer
              <select required value={form.customer} onChange={set("customer")}>
                <option value="">Choose…</option>
                {customerOptions.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
              </select>
            </label>
          ) : (
            <label>Customer<input value={me?.customer?.name ?? ""} disabled /></label>
          )}
        </div>
        <div className="form-row">
          <label>Group<input list="device-groups" value={form.group} onChange={set("group")} placeholder="e.g. Pump controllers" /></label>
          <label>Site<input value={form.site} onChange={set("site")} placeholder="e.g. Bergen North" /></label>
          <label><span>Board <span className="small">(optional)</span></span><input value={form.board} onChange={set("board")} placeholder="e.g. ESP32-S3" /></label>
        </div>
        <datalist id="device-groups">{o?.groups.map((g) => <option key={g} value={g} />)}</datalist>
        <label className="narrow">Activation
          <select value={form.years} onChange={set("years")}>
            {[1, 2, 3, 5, 10].map((y) => <option key={y} value={y}>{y} year{y > 1 ? "s" : ""}</option>)}
          </select>
        </label>
        {err && <div className="error-note">{err}</div>}
        <div className="row-gap end">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn primary" disabled={busy}>{busy ? "Adding…" : "Add device"}</button>
        </div>
      </form>
    </Dialog>
  );
}

/** Removes a device after the user types its ID. */
export function RemoveDeviceDialog({ id, name, onClose, onRemoved }: { id: string; name: string; onClose: () => void; onRemoved: () => void }) {
  return (
    <ConfirmDialog
      title={`Remove ${id}?`}
      confirmLabel="Remove device"
      typeToConfirm={id}
      onClose={onClose}
      onConfirm={async () => { await del(`/api/devices/${encodeURIComponent(id)}`); onRemoved(); }}
    >
      <p><b>{name}</b> leaves the fleet and its activation is revoked, so the device is refused the next time it connects.</p>
      <p className="muted">Its readings and events are kept for history and export. You can add the same ID again later; it gets a new activation.</p>
    </ConfirmDialog>
  );
}
