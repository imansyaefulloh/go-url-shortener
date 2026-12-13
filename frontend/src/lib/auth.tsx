import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { apiClient, HAS_SESSION_KEY, type AuthUser } from './api';

interface AuthContextValue {
  user: AuthUser | null;
  isInitializing: boolean;
  login: (email: string, password: string) => ReturnType<typeof apiClient.login>;
  register: (email: string, password: string) => ReturnType<typeof apiClient.register>;
  logout: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

function hasStoredSessionHint(): boolean {
  try {
    return localStorage.getItem(HAS_SESSION_KEY) === '1';
  } catch {
    return false;
  }
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<AuthUser | null>(() => apiClient.getAuthState().user);
  const [isInitializing, setIsInitializing] = useState<boolean>(() => {
    const initial = apiClient.getAuthState().user;
    return !initial && hasStoredSessionHint();
  });

  useEffect(() => {
    const unsubscribe = apiClient.subscribeAuth((snapshot) => {
      setUser(snapshot.user);
    });

    if (hasStoredSessionHint() && !apiClient.getAuthState().user) {
      void apiClient.refresh().finally(() => {
        setIsInitializing(false);
      });
    } else {
      setIsInitializing(false);
    }

    return unsubscribe;
  }, []);

  const value: AuthContextValue = {
    user,
    isInitializing,
    login: (email, password) => apiClient.login(email, password),
    register: (email, password) => apiClient.register(email, password),
    logout: () => apiClient.logout(),
  };

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

// eslint-disable-next-line react-refresh/only-export-components
export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return ctx;
}
