import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { api, type Account, type Me } from "./api";

interface AuthValue {
  me: Me | null;
  loading: boolean;
  login: (email: string, password: string) => Promise<void>;
  signup: (email: string, password: string, org: string) => Promise<void>;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
}

const Ctx = createContext<AuthValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);

  const refresh = async () => {
    try {
      setMe(await api.me());
    } catch {
      setMe(null);
    }
  };

  useEffect(() => {
    refresh().finally(() => setLoading(false));
  }, []);

  const value: AuthValue = {
    me,
    loading,
    login: async (email, password) => {
      await api.login(email, password);
      await refresh();
    },
    signup: async (email, password, org) => {
      await api.signup(email, password, org);
      await refresh();
    },
    logout: async () => {
      await api.logout();
      setMe(null);
    },
    refresh,
  };

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth() {
  const v = useContext(Ctx);
  if (!v) throw new Error("useAuth must be used inside AuthProvider");
  return v;
}

export type { Account };
