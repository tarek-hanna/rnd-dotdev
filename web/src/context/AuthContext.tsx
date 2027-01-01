import {
  type ReactNode,
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { api, setUnauthorizedHandler } from "../api/client";
import type { AuthMeResponse } from "../api/types";
import { useRouter } from "./RouterContext";

interface AuthContextValue {
  auth: AuthMeResponse | null;
  loading: boolean;
  refreshAuth: () => Promise<AuthMeResponse | null>;
  logout: () => Promise<void>;
  clearAuth: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const { navigate } = useRouter();
  const [auth, setAuth] = useState<AuthMeResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(true);

  const clearAuth = useCallback(() => {
    setAuth((current) => ({
      authenticated: false,
      readOnly: current?.readOnly ?? false,
      hostCapabilities: current?.hostCapabilities ?? { editors: false },
    }));
  }, []);

  const refreshAuth = useCallback(async (): Promise<AuthMeResponse | null> => {
    try {
      const data = await api.getAuthMe();
      setAuth(data);
      return data;
    } catch {
      clearAuth();
      return null;
    } finally {
      setLoading(false);
    }
  }, [clearAuth]);

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // Clear local session state even if server already invalidated the cookie.
    }
    clearAuth();
    navigate("/login", { replace: true });
  }, [clearAuth, navigate]);

  useEffect(() => {
    void refreshAuth();
  }, [refreshAuth]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      clearAuth();
      navigate("/login", { replace: true });
    });
    return () => {
      setUnauthorizedHandler(null);
    };
  }, [clearAuth, navigate]);

  const value = useMemo<AuthContextValue>(
    () => ({
      auth,
      loading,
      refreshAuth,
      logout,
      clearAuth,
    }),
    [auth, loading, refreshAuth, logout, clearAuth],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return ctx;
}
