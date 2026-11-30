import { createContext, ReactNode, useCallback, useContext, useEffect, useState } from "react";
import { ApiError, Me, SIGNED_OUT, api, post } from "./api";

type Session = { me: Me | null; loading: boolean; signIn: (email: string, password: string) => Promise<void>; signOut: () => Promise<void> };
const Ctx = createContext<Session>({ me: null, loading: true, signIn: async () => {}, signOut: async () => {} });

// The demo server (teloro-api with a simulated fleet) has no sign-in: the
// console then runs as a platform admin with only the demo pages.
const demo: Me = { user: { id: "demo", email: "demo", name: "Demo", role: "admin", customer: "", disabled: false, createdAt: "" }, canIssue: false, demo: true };

export function SessionProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);
  const load = useCallback(() => {
    api<Me>("/api/auth/me")
      .then(setMe)
      .catch((e: ApiError) => setMe(e.status === 404 ? demo : null))
      .finally(() => setLoading(false));
  }, []);
  useEffect(() => {
    load();
    const out = () => setMe(null);
    window.addEventListener(SIGNED_OUT, out);
    return () => window.removeEventListener(SIGNED_OUT, out);
  }, [load]);
  const signIn = async (email: string, password: string) => {
    await post("/api/auth/login", { email, password });
    load();
  };
  const signOut = async () => {
    await post("/api/auth/logout").catch(() => {});
    setMe(null);
  };
  return <Ctx.Provider value={{ me, loading, signIn, signOut }}>{children}</Ctx.Provider>;
}

export const useSession = () => useContext(Ctx);
