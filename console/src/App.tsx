import { NavLink, Route, Routes } from "react-router-dom";
import { useState } from "react";
import { useEventStream } from "./api";
import Overview from "./pages/Overview";
import Devices from "./pages/Devices";
import DeviceDetail from "./pages/DeviceDetail";
import Events from "./pages/Events";
import Ota from "./pages/Ota";

const nav = [
  { to: "/", label: "Overview", icon: "M3 13h8V3H3v10zm0 8h8v-6H3v6zm10 0h8V11h-8v10zm0-18v6h8V3h-8z" },
  { to: "/devices", label: "Devices", icon: "M7 2h10a2 2 0 012 2v16a2 2 0 01-2 2H7a2 2 0 01-2-2V4a2 2 0 012-2zm5 17a1 1 0 100-2 1 1 0 000 2z" },
  { to: "/events", label: "Live events", icon: "M3 12h4l3-8 4 16 3-8h4" },
  { to: "/ota", label: "OTA updates", icon: "M12 3v12m0 0l-4-4m4 4l4-4M4 17v2a2 2 0 002 2h12a2 2 0 002-2v-2" },
];

export default function App() {
  const [lastEvent, setLastEvent] = useState<number>(0);
  const live = useEventStream(() => setLastEvent(Date.now()));
  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <svg viewBox="0 0 32 32" width="28" height="28" aria-hidden>
            <rect width="32" height="32" rx="8" fill="var(--accent)" />
            <path d="M9 11h14M16 11v12" stroke="white" strokeWidth="3.5" strokeLinecap="round" />
          </svg>
          <div>
            <b>Teloro</b>
            <span>Console</span>
          </div>
        </div>
        <nav>
          {nav.map((n) => (
            <NavLink key={n.to} to={n.to} end={n.to === "/"} className={({ isActive }) => (isActive ? "active" : "")}>
              <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden>
                <path d={n.icon} fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
              {n.label}
            </NavLink>
          ))}
        </nav>
        <div className="sidebar-foot">
          <span className={`dot ${live ? "on" : "off"} ${Date.now() - lastEvent < 1500 ? "pulse" : ""}`} />
          {live ? "Live" : "Reconnecting…"}
        </div>
      </aside>
      <main className="content">
        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/devices" element={<Devices />} />
          <Route path="/devices/:id" element={<DeviceDetail />} />
          <Route path="/events" element={<Events />} />
          <Route path="/ota" element={<Ota />} />
          <Route path="*" element={<div className="empty">Page not found.</div>} />
        </Routes>
      </main>
    </div>
  );
}
