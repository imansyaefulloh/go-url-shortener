import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient, HAS_SESSION_KEY, resetApiClientForTests, type ShortLink } from '../lib/api';
import { AuthProvider } from '../lib/auth';
import { AppRoutes } from '../routes/AppRouter';

function makeLink(overrides: Partial<ShortLink> = {}): ShortLink {
  return {
    id: 'link-1',
    code: 'abc1234',
    short_url: 'http://localhost:8088/abc1234',
    original_url: 'https://example.com/long',
    click_count: 42,
    expires_at: null,
    created_at: '2026-12-13T00:00:00Z',
    ...overrides,
  };
}

function renderApp(initialEntry = '/dashboard') {
  return render(
    <AuthProvider>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AppRoutes />
      </MemoryRouter>
    </AuthProvider>,
  );
}

async function authenticateViaFetch(links: ShortLink[] = [], total = links.length) {
  localStorage.setItem(HAS_SESSION_KEY, '1');
  vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
    new Response(
      JSON.stringify({
        access_token: 'jwt-valid',
        user: { id: 'user-1', email: 'alice@example.com' },
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    ),
  );
  const listSpy = vi.spyOn(apiClient, 'listLinks').mockResolvedValue({
    ok: true,
    status: 200,
    data: { items: links, total, limit: 10, offset: 0 },
  });
  return { listSpy };
}

describe('DashboardPage & ProtectedRoute', () => {
  beforeEach(() => {
    localStorage.clear();
    resetApiClientForTests();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('waits on isInitializing silent refresh before redirecting and keeps user on /dashboard when refresh succeeds', async () => {
    localStorage.setItem(HAS_SESSION_KEY, '1');

    let resolveRefresh!: (value: Response) => void;
    const pendingRefresh = new Promise<Response>((resolve) => {
      resolveRefresh = resolve;
    });
    vi.spyOn(globalThis, 'fetch').mockReturnValueOnce(pendingRefresh);
    vi.spyOn(apiClient, 'listLinks').mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: { items: [], total: 0, limit: 10, offset: 0 },
    });

    renderApp('/dashboard');

    expect(screen.getByRole('status')).toHaveTextContent(/checking session/i);
    expect(screen.queryByRole('heading', { name: /log in/i })).not.toBeInTheDocument();

    resolveRefresh(
      new Response(
        JSON.stringify({
          access_token: 'jwt-restored',
          user: { id: 'user-1', email: 'alice@example.com' },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    expect(await screen.findByRole('heading', { name: /dashboard/i })).toBeInTheDocument();
    expect(screen.getByText('alice@example.com')).toBeInTheDocument();
  });

  it('redirects to /login immediately when no session exists, and after 401 refresh failure', async () => {
    renderApp('/dashboard');
    expect(await screen.findByRole('heading', { name: /log in/i })).toBeInTheDocument();

    resetApiClientForTests();
    localStorage.setItem(HAS_SESSION_KEY, '1');
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ error: { code: 'UNAUTHORIZED', message: 'Expired', request_id: 'r1' } }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    renderApp('/dashboard');
    expect(await screen.findByRole('heading', { name: /log in/i })).toBeInTheDocument();
    expect(localStorage.getItem(HAS_SESSION_KEY)).toBeNull();
  });

  it('creates link with custom alias and expiration, locks submit while in flight, reuses key on network error, and rotates on edit/201', async () => {
    const user = userEvent.setup();
    const { listSpy } = await authenticateViaFetch();

    let resolveFirst!: (value: Awaited<ReturnType<typeof apiClient.shorten>>) => void;
    const pendingFirst = new Promise<Awaited<ReturnType<typeof apiClient.shorten>>>((resolve) => {
      resolveFirst = resolve;
    });

    const shortenSpy = vi
      .spyOn(apiClient, 'shorten')
      .mockReturnValueOnce(pendingFirst)
      .mockResolvedValueOnce({
        ok: true,
        status: 201,
        data: makeLink({ code: 'my-alias', short_url: 'http://localhost:8088/my-alias' }),
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 201,
        data: makeLink({ id: 'link-2', code: 'second', short_url: 'http://localhost:8088/second' }),
      });

    renderApp('/dashboard');
    expect(await screen.findByRole('heading', { name: /dashboard/i })).toBeInTheDocument();

    const urlInput = screen.getByLabelText(/destination url/i);
    const aliasInput = screen.getByLabelText(/custom alias/i);
    const expiresInput = screen.getByLabelText(/expires at/i);
    const submitBtn = screen.getByRole('button', { name: /create link/i });

    await user.type(urlInput, 'https://example.com/custom');
    await user.type(aliasInput, 'my-alias');
    await user.type(expiresInput, '2026-12-31T12:00');
    await user.click(submitBtn);

    expect(submitBtn).toBeDisabled();
    expect(shortenSpy).toHaveBeenCalledTimes(1);
    const [payload1, key1] = shortenSpy.mock.calls[0];
    expect(payload1.original_url).toBe('https://example.com/custom');
    expect(payload1.custom_alias).toBe('my-alias');
    expect(payload1.expires_at).toBe(new Date('2026-12-31T12:00').toISOString());
    expect(key1).toBeTruthy();

    resolveFirst({ ok: false, status: 503, error: { code: 'BUSY', message: 'Temporary error', request_id: 'r1' } });
    expect(await screen.findByRole('alert')).toHaveTextContent('Temporary error');
    await waitFor(() => expect(submitBtn).not.toBeDisabled());

    // Retry without editing -> reuses same Idempotency-Key
    await user.click(submitBtn);
    await waitFor(() => expect(shortenSpy).toHaveBeenCalledTimes(2));
    expect(shortenSpy.mock.calls[1][1]).toBe(key1);
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2));

    // After 201, form resets and key rotates
    expect((urlInput as HTMLInputElement).value).toBe('');
    await user.type(urlInput, 'https://example.com/next');
    await user.click(submitBtn);
    await waitFor(() => expect(shortenSpy).toHaveBeenCalledTimes(3));
    expect(shortenSpy.mock.calls[2][1]).not.toBe(key1);
  });

  it('displays click counts and supports pagination', async () => {
    const user = userEvent.setup();
    await authenticateViaFetch();
    const listSpy = vi
      .spyOn(apiClient, 'listLinks')
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        data: { items: [makeLink({ click_count: 42 })], total: 15, limit: 10, offset: 0 },
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        data: { items: [makeLink({ id: 'link-11', code: 'page2', click_count: 7 })], total: 15, limit: 10, offset: 10 },
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        data: { items: [makeLink({ click_count: 42 })], total: 15, limit: 10, offset: 0 },
      });

    renderApp('/dashboard');

    expect((await screen.findAllByText('42')).length).toBeGreaterThan(0);
    expect(screen.getByText('http://localhost:8088/abc1234')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /next/i }));
    await waitFor(() => expect(listSpy).toHaveBeenCalledWith(10, 10));
    expect((await screen.findAllByText('7')).length).toBeGreaterThan(0);

    await user.click(screen.getByRole('button', { name: /previous/i }));
    await waitFor(() => expect(listSpy).toHaveBeenCalledWith(10, 0));
  });

  it('deletes a link and refreshes the list', async () => {
    const user = userEvent.setup();
    const link = makeLink();
    const { listSpy } = await authenticateViaFetch([link], 1);
    const deleteSpy = vi.spyOn(apiClient, 'deleteLink').mockResolvedValueOnce({
      ok: true,
      status: 204,
      data: undefined,
    });

    renderApp('/dashboard');

    const deleteBtn = await screen.findByRole('button', { name: /delete/i });
    await user.click(deleteBtn);

    expect(deleteSpy).toHaveBeenCalledWith(link.id);
    await waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2));
  });

  it('logs out and redirects to /login', async () => {
    const user = userEvent.setup();
    await authenticateViaFetch();

    renderApp('/dashboard');

    const logoutBtn = await screen.findByRole('button', { name: /log out/i });
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    await user.click(logoutBtn);

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/logout',
      expect.objectContaining({ method: 'POST' }),
    );
    expect(await screen.findByRole('heading', { name: /log in/i })).toBeInTheDocument();
  });
});
