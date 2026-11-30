import { useEffect, useState } from "react";

export type ThemePref = "auto" | "light" | "dark";
const KEY = "teloro-theme";
const media = () => window.matchMedia?.("(prefers-color-scheme: dark)");

function read(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    return v === "light" || v === "dark" ? v : "auto";
  } catch {
    return "auto"; // storage can be unavailable (private mode, embedded frames)
  }
}

function apply(p: ThemePref) {
  const dark = p === "dark" || (p === "auto" && !!media()?.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
}

/** Light, dark, or follow the computer's setting; remembered per browser. */
export function useTheme() {
  const [pref, setPref] = useState<ThemePref>(read);
  useEffect(() => {
    apply(pref);
    try { localStorage.setItem(KEY, pref); } catch { /* not remembered */ }
    const m = media();
    if (pref !== "auto" || !m) return;
    const on = () => apply("auto");
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, [pref]);
  return [pref, setPref] as const;
}
