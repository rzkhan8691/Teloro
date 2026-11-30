import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import { ReactNode, useState } from "react";
import { Me, Role, atLeast, isPlatform, useEventStream } from "./api";
import { useSession } from "./session";
import { ThemePref, useTheme } from "./theme";
import Overview from "./pages/Overview";
import Devices from "./pages/Devices";
import DeviceDetail from "./pages/DeviceDetail";
import Events from "./pages/Events";
import Ota from "./pages/Ota";
import Alerts from "./pages/Alerts";
import Integrations from "./pages/Integrations";
import Customers from "./pages/Customers";
import Users from "./pages/Users";
import Licensing from "./pages/Licensing";
import BillingPage from "./pages/Billing";
import Login from "./pages/Login";

type NavItem = { to: string; label: string; icon: string; el: ReactNode; min?: Role; platform?: boolean; real?: boolean };

const sections: { title: string; items: NavItem[] }[] = [
  {
    title: "Monitor",
    items: [
      { to: "/", label: "Overview", el: <Overview />, icon: "M3 13h8V3H3v10zm0 8h8v-6H3v6zm10 0h8V11h-8v10zm0-18v6h8V3h-8z" },
      { to: "/devices", label: "Devices", el: <Devices />, icon: "M7 2h10a2 2 0 012 2v16a2 2 0 01-2 2H7a2 2 0 01-2-2V4a2 2 0 012-2zm5 17a1 1 0 100-2 1 1 0 000 2z" },
      { to: "/events", label: "Live events", el: <Events />, icon: "M3 12h4l3-8 4 16 3-8h4" },
      { to: "/alerts", label: "Alerts & rules", el: <Alerts />, real: true, icon: "M12 3a6 6 0 00-6 6v4l-2 3h16l-2-3V9a6 6 0 00-6-6zm-2 16a2 2 0 004 0" },
    ],
  },
  {
    title: "Connect",
    items: [
      { to: "/integrations", label: "Integrations", el: <Integrations />, real: true, icon: "M10 14l-2 2a3 3 0 01-4-4l3-3a3 3 0 014 0m3 1l2-2a3 3 0 014 4l-3 3a3 3 0 01-4 0" },
      { to: "/ota", label: "OTA updates", el: <Ota />, platform: true, icon: "M12 3v12m0 0l-4-4m4 4l4-4M4 17v2a2 2 0 002 2h12a2 2 0 002-2v-2" },
    ],
  },
  {
    title: "Account",
    items: [
      { to: "/customers", label: "Customers", el: <Customers />, platform: true, real: true, icon: "M4 21V7l8-4 8 4v14M9 21v-6h6v6" },
      { to: "/users", label: "Users & roles", el: <Users />, min: "admin", real: true, icon: "M16 11a4 4 0 10-8 0 4 4 0 008 0zM4 21a8 8 0 0116 0" },
      { to: "/licensing", label: "Licensing", el: <Licensing />, real: true, icon: "M7 11V7a5 5 0 0110 0v4M5 11h14v10H5z" },
      { to: "/billing", label: "Billing", el: <BillingPage />, min: "admin", real: true, icon: "M3 6h18v12H3zM3 10h18M7 15h4" },
    ],
  },
];

function allowed(me: Me, n: NavItem) {
  if (me.demo && n.real) return false;
  if (n.platform && !isPlatform(me)) return false;
  return !n.min || atLeast(me, n.min);
}

function ThemeSwitch() {
  const [pref, setPref] = useTheme();
  return (
    <div className="theme-switch" role="group" aria-label="Theme">
      {(["auto", "light", "dark"] as ThemePref[]).map((t) => (
        <button key={t} className={pref === t ? "on" : ""} aria-pressed={pref === t} onClick={() => setPref(t)}>{t}</button>
      ))}
    </div>
  );
}

function UserBox({ me }: { me: Me }) {
  const { signOut } = useSession();
  if (me.demo) return <div className="userbox muted small">Demo fleet (no sign-in)</div>;
  return (
    <div className="userbox">
      <div className="userbox-name">{me.user.name || me.user.email}</div>
      <div className="small">{me.customer ? me.customer.name : "Teloro platform"} · {me.user.role}</div>
      <button className="linkbtn" onClick={signOut}>Sign out</button>
    </div>
  );
}

export default function App() {
  const { me, loading } = useSession();
  const [lastEvent, setLastEvent] = useState<number>(0);
  const live = useEventStream(me ? () => setLastEvent(Date.now()) : null);
  if (loading) return <div className="empty">Loading…</div>;
  if (!me) return <Login />;
  const visible = sections.map((s) => ({ ...s, items: s.items.filter((n) => allowed(me, n)) })).filter((s) => s.items.length);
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
          {visible.map((s) => (
            <div key={s.title} className="nav-section">
              <div className="nav-title">{s.title}</div>
              {s.items.map((n) => (
                <NavLink key={n.to} to={n.to} end={n.to === "/"} className={({ isActive }) => (isActive ? "active" : "")}>
                  <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden>
                    <path d={n.icon} fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                  {n.label}
                </NavLink>
              ))}
            </div>
          ))}
        </nav>
        <div className="sidebar-foot">
          <div className="live-line">
            <span className={`dot ${live ? "on" : "off"} ${Date.now() - lastEvent < 1500 ? "pulse" : ""}`} />
            {live ? "Live" : "Reconnecting…"}
          </div>
          <ThemeSwitch />
          <UserBox me={me} />
        </div>
      </aside>
      <main className="content">
        <Routes>
          {visible.flatMap((s) => s.items).map((n) => <Route key={n.to} path={n.to} element={n.el} />)}
          <Route path="/devices/:id" element={<DeviceDetail />} />
          <Route path="*" element={me ? <Navigate to="/" replace /> : null} />
        </Routes>
      </main>
    </div>
  );
}
