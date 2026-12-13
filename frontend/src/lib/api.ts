export const HAS_SESSION_KEY = 'has_session';
export const AUTH_CHANNEL_NAME = 'auth';

const API_BASE_URL = (import.meta.env.VITE_API_BASE_URL ?? '').replace(/\/+$/, '');

export interface ApiErrorBody {
  code: string;
  message: string;
  request_id: string;
}

export type ApiResult<T> =
  | { ok: true; status: number; data: T }
  | { ok: false; status: number; error: ApiErrorBody };

export interface AuthUser {
  id: string;
  email: string;
}

export interface AuthResponse {
  access_token: string;
  user: AuthUser;
}

export interface MessageResponse {
  message: string;
}

export interface ShortLink {
  id: string;
  code: string;
  short_url: string;
  original_url: string;
  click_count: number;
  expires_at: string | null;
  created_at: string;
}

export interface ListLinksResponse {
  items: ShortLink[];
  total: number;
  limit: number;
  offset: number;
}

export interface CreateLinkPayload {
  original_url: string;
  custom_alias?: string;
  expires_at?: string;
}

export interface AuthStateSnapshot {
  user: AuthUser | null;
  accessToken: string | null;
}

type AuthBroadcastMessage =
  | { type: 'REFRESH'; access_token: string; user: AuthUser }
  | { type: 'LOGOUT' };

let accessToken: string | null = null;
let currentUser: AuthUser | null = null;
let tokenEpoch = 0;
let refreshPromise: Promise<boolean> | null = null;
let authChannel: BroadcastChannel | null = null;
const authListeners = new Set<(state: AuthStateSnapshot) => void>();

export function generateUUID(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return globalThis.crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  globalThis.crypto.getRandomValues(bytes);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

function notifyAuthListeners(): void {
  const snapshot: AuthStateSnapshot = { user: currentUser, accessToken };
  for (const listener of authListeners) {
    listener(snapshot);
  }
}

function setHasSession(enabled: boolean): void {
  try {
    if (enabled) {
      localStorage.setItem(HAS_SESSION_KEY, '1');
    } else {
      localStorage.removeItem(HAS_SESSION_KEY);
    }
  } catch {
    // Ignore storage errors in restricted contexts.
  }
}

function ensureAuthChannel(): BroadcastChannel | null {
  if (typeof BroadcastChannel === 'undefined') {
    return null;
  }
  if (!authChannel) {
    authChannel = new BroadcastChannel(AUTH_CHANNEL_NAME);
    authChannel.addEventListener('message', (event: MessageEvent<AuthBroadcastMessage>) => {
      const msg = event.data;
      if (!msg || typeof msg !== 'object') return;
      if (msg.type === 'REFRESH') {
        accessToken = msg.access_token;
        currentUser = msg.user;
        tokenEpoch++;
        setHasSession(true);
        notifyAuthListeners();
      } else if (msg.type === 'LOGOUT') {
        accessToken = null;
        currentUser = null;
        tokenEpoch++;
        setHasSession(false);
        notifyAuthListeners();
      }
    });
  }
  return authChannel;
}

function postAuthMessage(msg: AuthBroadcastMessage): void {
  ensureAuthChannel()?.postMessage(msg);
}

function applyAuthSuccess(data: AuthResponse, broadcast: boolean): void {
  accessToken = data.access_token;
  currentUser = data.user;
  tokenEpoch++;
  setHasSession(true);
  if (broadcast) {
    postAuthMessage({ type: 'REFRESH', access_token: data.access_token, user: data.user });
  }
  notifyAuthListeners();
}

function clearAuthState(clearStorage: boolean, broadcast: boolean): void {
  accessToken = null;
  currentUser = null;
  tokenEpoch++;
  if (clearStorage) {
    setHasSession(false);
  }
  if (broadcast) {
    postAuthMessage({ type: 'LOGOUT' });
  }
  notifyAuthListeners();
}

async function performRefreshRequest(): Promise<boolean> {
  const startEpoch = tokenEpoch;

  const run = async (): Promise<boolean> => {
    if (tokenEpoch > startEpoch && accessToken && currentUser) {
      return true;
    }

    try {
      const res = await fetch(`${API_BASE_URL}/api/v1/auth/refresh`, {
        method: 'POST',
        credentials: 'include',
      });

      if (res.ok) {
        const data = (await res.json()) as AuthResponse;
        applyAuthSuccess(data, true);
        return true;
      }

      if (res.status === 401) {
        clearAuthState(true, false);
        return false;
      }

      // Preserve has_session on transient 503/5xx errors.
      accessToken = null;
      currentUser = null;
      notifyAuthListeners();
      return false;
    } catch {
      accessToken = null;
      currentUser = null;
      notifyAuthListeners();
      return false;
    }
  };

  if (typeof navigator !== 'undefined' && navigator.locks?.request) {
    return navigator.locks.request('auth-refresh', run);
  }
  return run();
}

async function refreshAccessToken(): Promise<boolean> {
  if (!refreshPromise) {
    refreshPromise = performRefreshRequest().finally(() => {
      refreshPromise = null;
    });
  }
  return refreshPromise;
}

async function parseErrorResponse(res: Response): Promise<ApiErrorBody> {
  try {
    const json = (await res.json()) as { error?: Partial<ApiErrorBody> };
    if (json?.error?.message) {
      return {
        code: json.error.code ?? 'HTTP_ERROR',
        message: json.error.message,
        request_id: json.error.request_id ?? '',
      };
    }
  } catch {
    // Fallback for non-JSON errors.
  }
  return {
    code: 'HTTP_ERROR',
    message: `Request failed with status ${res.status}.`,
    request_id: '',
  };
}

async function request<T>(
  path: string,
  init: RequestInit = {},
  options: { retryOn401?: boolean } = {},
): Promise<ApiResult<T>> {
  const retryOn401 = options.retryOn401 ?? true;
  ensureAuthChannel();

  const send = async (): Promise<Response> => {
    const headers: Record<string, string> = {
      ...(init.headers as Record<string, string> | undefined),
    };
    if (accessToken) {
      headers.Authorization = `Bearer ${accessToken}`;
    }
    return fetch(`${API_BASE_URL}${path}`, {
      ...init,
      headers,
      credentials: 'include',
    });
  };

  let res = await send();
  if (res.status === 401 && retryOn401) {
    const refreshed = await refreshAccessToken();
    if (refreshed) {
      res = await send();
    }
  }

  if (!res.ok) {
    return {
      ok: false,
      status: res.status,
      error: await parseErrorResponse(res),
    };
  }

  if (res.status === 204) {
    return { ok: true, status: 204, data: undefined as T };
  }

  const data = (await res.json()) as T;
  return { ok: true, status: res.status, data };
}

export const apiClient = {
  async register(email: string, password: string): Promise<ApiResult<MessageResponse>> {
    return request<MessageResponse>(
      '/api/v1/auth/register',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email, password }),
      },
      { retryOn401: false },
    );
  },

  async verifyEmail(token: string): Promise<ApiResult<AuthResponse>> {
    const res = await request<AuthResponse>(
      '/api/v1/auth/verify-email',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ token }),
      },
      { retryOn401: false },
    );
    if (res.ok) {
      applyAuthSuccess(res.data, true);
    }
    return res;
  },

  async resendVerification(email: string): Promise<ApiResult<MessageResponse>> {
    return request<MessageResponse>(
      '/api/v1/auth/resend-verification',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email }),
      },
      { retryOn401: false },
    );
  },

  async login(email: string, password: string): Promise<ApiResult<AuthResponse>> {
    const res = await request<AuthResponse>(
      '/api/v1/auth/login',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email, password }),
      },
      { retryOn401: false },
    );
    if (res.ok) {
      applyAuthSuccess(res.data, true);
    }
    return res;
  },

  async refresh(): Promise<boolean> {
    ensureAuthChannel();
    return refreshAccessToken();
  },

  async logout(): Promise<void> {
    try {
      await fetch(`${API_BASE_URL}/api/v1/auth/logout`, {
        method: 'POST',
        credentials: 'include',
      });
    } finally {
      clearAuthState(true, true);
    }
  },

  async forgotPassword(email: string): Promise<ApiResult<MessageResponse>> {
    return request<MessageResponse>(
      '/api/v1/auth/forgot-password',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email }),
      },
      { retryOn401: false },
    );
  },

  async resetPassword(token: string, newPassword: string): Promise<ApiResult<MessageResponse>> {
    return request<MessageResponse>(
      '/api/v1/auth/reset-password',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ token, new_password: newPassword }),
      },
      { retryOn401: false },
    );
  },

  async shorten(payload: CreateLinkPayload, idempotencyKey?: string): Promise<ApiResult<ShortLink>> {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
    };
    if (idempotencyKey) {
      headers['Idempotency-Key'] = idempotencyKey;
    }
    return request<ShortLink>('/api/v1/links', {
      method: 'POST',
      headers,
      body: JSON.stringify(payload),
    });
  },

  async listLinks(limit = 20, offset = 0): Promise<ApiResult<ListLinksResponse>> {
    return request<ListLinksResponse>(`/api/v1/links?limit=${limit}&offset=${offset}`, {
      method: 'GET',
    });
  },

  async getLink(id: string): Promise<ApiResult<ShortLink>> {
    return request<ShortLink>(`/api/v1/links/${encodeURIComponent(id)}`, {
      method: 'GET',
    });
  },

  async deleteLink(id: string): Promise<ApiResult<void>> {
    return request<void>(`/api/v1/links/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  subscribeAuth(listener: (state: AuthStateSnapshot) => void): () => void {
    ensureAuthChannel();
    authListeners.add(listener);
    return () => {
      authListeners.delete(listener);
    };
  },

  getAuthState(): AuthStateSnapshot {
    return { user: currentUser, accessToken };
  },
};

export function resetApiClientForTests(): void {
  accessToken = null;
  currentUser = null;
  tokenEpoch = 0;
  refreshPromise = null;
  authChannel?.close();
  authChannel = null;
  authListeners.clear();
}
