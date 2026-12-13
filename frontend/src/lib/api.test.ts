import { createElement } from 'react';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, waitFor, act } from '@testing-library/react';
import { apiClient, generateUUID, resetApiClientForTests } from './api';
import { AuthProvider, useAuth } from './auth';

function AuthProbe() {
  const { user, isInitializing } = useAuth();
  if (isInitializing) {
    return createElement('div', null, 'initializing');
  }
  return createElement('div', null, user ? `user:${user.email}` : 'anon');
}

class MockBroadcastChannel {
  static channels = new Map<string, Set<MockBroadcastChannel>>();
  name: string;
  onmessage: ((event: MessageEvent) => void) | null = null;
  private listeners = new Set<(event: MessageEvent) => void>();

  constructor(name: string) {
    this.name = name;
    const group = MockBroadcastChannel.channels.get(name) ?? new Set();
    group.add(this);
    MockBroadcastChannel.channels.set(name, group);
  }

  addEventListener(type: string, cb: (event: MessageEvent) => void) {
    if (type === 'message') {
      this.listeners.add(cb);
    }
  }

  removeEventListener(type: string, cb: (event: MessageEvent) => void) {
    if (type === 'message') {
      this.listeners.delete(cb);
    }
  }

  postMessage(data: unknown) {
    const group = MockBroadcastChannel.channels.get(this.name);
    if (!group) return;
    for (const ch of group) {
      if (ch === this) continue;
      const evt = new MessageEvent('message', { data });
      ch.onmessage?.(evt);
      for (const cb of ch.listeners) {
        cb(evt);
      }
    }
  }

  close() {
    MockBroadcastChannel.channels.get(this.name)?.delete(this);
  }

  static reset() {
    MockBroadcastChannel.channels.clear();
  }
}

describe('apiClient & AuthProvider', () => {
  beforeEach(() => {
    localStorage.clear();
    resetApiClientForTests();
    MockBroadcastChannel.reset();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('generateUUID uses crypto.randomUUID and falls back safely without randomUUID', () => {
    const uuidRegex = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
    expect(generateUUID()).toMatch(uuidRegex);

    const origCrypto = globalThis.crypto;
    vi.stubGlobal('crypto', {
      getRandomValues: origCrypto.getRandomValues.bind(origCrypto),
    });
    expect(generateUUID()).toMatch(uuidRegex);
  });

  it('forwards caller-supplied Idempotency-Key and credentials: include on shorten()', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          id: 'l-1',
          code: 'abc1234',
          short_url: 'http://localhost:8088/abc1234',
          original_url: 'https://example.com',
          click_count: 0,
          expires_at: null,
          created_at: '2026-12-13T00:00:00Z',
        }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    vi.stubGlobal('fetch', fetchMock);

    const res = await apiClient.shorten({ original_url: 'https://example.com' }, 'idem-key-123');
    expect(res.ok).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/links');
    expect(init.credentials).toBe('include');
    expect((init.headers as Record<string, string>)['Idempotency-Key']).toBe('idem-key-123');
  });

  it('anonymous mount without has_session makes zero /refresh calls', async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);

    render(createElement(AuthProvider, null, createElement(AuthProbe)));

    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument());
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('clears has_session on /refresh 401 and preserves has_session on /refresh 503', async () => {
    localStorage.setItem('has_session', '1');
    const fetch401 = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: { code: 'INVALID_REFRESH_TOKEN', message: 'expired', request_id: 'r1' } }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.stubGlobal('fetch', fetch401);

    const { unmount } = render(createElement(AuthProvider, null, createElement(AuthProbe)));
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument());
    expect(localStorage.getItem('has_session')).toBeNull();
    unmount();

    resetApiClientForTests();
    localStorage.setItem('has_session', '1');
    const fetch503 = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: { code: 'SESSION_STORE_UNAVAILABLE', message: 'down', request_id: 'r2' } }), {
        status: 503,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.stubGlobal('fetch', fetch503);

    render(createElement(AuthProvider, null, createElement(AuthProbe)));
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument());
    expect(localStorage.getItem('has_session')).toBe('1');
  });

  it('coalesces concurrent 401s via in-memory refreshPromise and enforces max 1 retry', async () => {
    let refreshCalls = 0;
    let listCalls = 0;

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === '/api/v1/auth/refresh') {
        refreshCalls++;
        return new Response(
          JSON.stringify({ access_token: 'fresh-jwt', user: { id: 'u1', email: 'a@b.com' } }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.startsWith('/api/v1/links')) {
        listCalls++;
        const auth = (init?.headers as Record<string, string>)?.Authorization;
        if (auth !== 'Bearer fresh-jwt') {
          return new Response(JSON.stringify({ error: { code: 'UNAUTHORIZED', message: 'expired', request_id: 'r' } }), {
            status: 401,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ items: [], total: 0, limit: 20, offset: 0 }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      throw new Error(`unexpected URL ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);

    const [r1, r2] = await Promise.all([apiClient.listLinks(), apiClient.listLinks()]);
    expect(r1.ok).toBe(true);
    expect(r2.ok).toBe(true);
    expect(refreshCalls).toBe(1);
    expect(listCalls).toBe(4);

    // Max 1 retry: if retried request also returns 401, do not loop.
    resetApiClientForTests();
    let always401Refresh = 0;
    const fetchAlways401 = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === '/api/v1/auth/refresh') {
        always401Refresh++;
        return new Response(
          JSON.stringify({ access_token: 'still-bad', user: { id: 'u1', email: 'a@b.com' } }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ error: { code: 'UNAUTHORIZED', message: 'nope', request_id: 'r' } }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      });
    });
    vi.stubGlobal('fetch', fetchAlways401);

    const failRes = await apiClient.listLinks();
    expect(failRes.ok).toBe(false);
    if (!failRes.ok) {
      expect(failRes.status).toBe(401);
    }
    expect(always401Refresh).toBe(1);
  });

  it('uses navigator.locks and BroadcastChannel REFRESH & LOGOUT across tabs', async () => {
    vi.stubGlobal('BroadcastChannel', MockBroadcastChannel);
    const lockRequest = vi.fn(async (_name: string, fn: () => Promise<unknown>) => fn());
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request: lockRequest },
    });

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({ access_token: 'locked-jwt', user: { id: 'u9', email: 'tab@example.com' } }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    vi.stubGlobal('fetch', fetchMock);

    const peerChannel = new MockBroadcastChannel('auth');
    const received: unknown[] = [];
    peerChannel.addEventListener('message', (e) => received.push(e.data));

    const ok = await apiClient.refresh();
    expect(ok).toBe(true);
    expect(lockRequest).toHaveBeenCalledWith('auth-refresh', expect.any(Function));
    expect(received).toContainEqual({
      type: 'REFRESH',
      access_token: 'locked-jwt',
      user: { id: 'u9', email: 'tab@example.com' },
    });

    // Receiving REFRESH from another tab updates state without calling fetch.
    resetApiClientForTests();
    vi.stubGlobal('BroadcastChannel', MockBroadcastChannel);
    vi.stubGlobal('fetch', vi.fn());

    render(createElement(AuthProvider, null, createElement(AuthProbe)));
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument());

    const sender = new MockBroadcastChannel('auth');
    act(() => {
      sender.postMessage({
        type: 'REFRESH',
        access_token: 'peer-jwt',
        user: { id: 'u2', email: 'peer@example.com' },
      });
    });
    await waitFor(() => expect(screen.getByText('user:peer@example.com')).toBeInTheDocument());

    // Receiving LOGOUT clears auth state and has_session.
    localStorage.setItem('has_session', '1');
    act(() => {
      sender.postMessage({ type: 'LOGOUT' });
    });
    await waitFor(() => expect(screen.getByText('anon')).toBeInTheDocument());
    expect(localStorage.getItem('has_session')).toBeNull();
  });
});
