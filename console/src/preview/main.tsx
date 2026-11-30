// Entry for the clickable preview: the real console, with mock.ts standing in
// for the server. Build with `npm run build:preview` (output in dist-preview/).
import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import App from "../App";
import { SessionProvider } from "../session";
import { actAs, currentActor, install, previewUsers } from "./mock";
import "../styles.css";
import "./preview.css";

install();

function Switcher({ onSwitch }: { onSwitch: () => void }) {
  const [open, setOpen] = useState(true);
  const [cur, setCur] = useState(currentActor());
  useEffect(() => { const t = setInterval(() => setCur(currentActor()), 500); return () => clearInterval(t); }, []);
  if (!open) return <button className="pv-tab" onClick={() => setOpen(true)}>Preview</button>;
  return (
    <div className="pv-box">
      <div className="pv-head"><b>Preview</b><button className="linkbtn" onClick={() => setOpen(false)}>hide</button></div>
      <p>Simulated fleet of 120 devices for 3 customers. Changes you make last until the page reloads.</p>
      <label>View as
        <select value={cur} onChange={(e) => { actAs(e.target.value); setCur(e.target.value); onSwitch(); }}>
          {!cur && <option value="">(signed out)</option>}
          {previewUsers.filter((u) => !u.disabled).map((u) => (
            <option key={u.id} value={u.id}>{u.name}: {u.customer ? u.customer : "platform"} {u.role}</option>
          ))}
        </select>
      </label>
      {!cur && <p>On the sign-in page, use any email above with any password.</p>}
    </div>
  );
}

function Root() {
  const [k, setK] = useState(0);
  return (
    <>
      <MemoryRouter key={k}>
        <SessionProvider>
          <App />
        </SessionProvider>
      </MemoryRouter>
      <Switcher onSwitch={() => setK((n) => n + 1)} />
    </>
  );
}

createRoot(document.getElementById("root")!).render(<StrictMode><Root /></StrictMode>);
