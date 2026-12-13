import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { StrictMode } from 'react';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient, resetApiClientForTests } from '../lib/api';
import { AuthProvider } from '../lib/auth';
import { AppRoutes } from '../routes/AppRouter';

function renderAtRoute(initialEntry: string) {
  return render(
    <StrictMode>
      <AuthProvider>
        <MemoryRouter initialEntries={[initialEntry]}>
          <AppRoutes />
        </MemoryRouter>
      </AuthProvider>
    </StrictMode>,
  );
}

describe('VerifyEmailPage', () => {
  beforeEach(() => {
    localStorage.clear();
    resetApiClientForTests();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('verifies token once under StrictMode, activates session, and redirects to /dashboard', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          access_token: 'jwt-verified-1',
          user: { id: 'user-9', email: 'verified@example.com' },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    vi.spyOn(apiClient, 'listLinks').mockResolvedValue({
      ok: true,
      status: 200,
      data: { items: [], total: 0, limit: 10, offset: 0 },
    });

    renderAtRoute('/verify-email?token=verify-tok-1');

    expect(await screen.findByRole('heading', { name: /dashboard/i })).toBeInTheDocument();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/verify-email',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ token: 'verify-tok-1' }),
      }),
    );
  });

  it('shows missing token state when token query param is absent', async () => {
    renderAtRoute('/verify-email');

    expect(await screen.findByRole('alert')).toHaveTextContent(/missing a token/i);
    expect(screen.getAllByRole('link', { name: /log in/i }).length).toBeGreaterThanOrEqual(1);
  });

  it('shows error and allows resending verification email on invalid/expired token', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: {
              code: 'INVALID_VERIFICATION_TOKEN',
              message: 'Verification link is invalid or has expired.',
              request_id: 'req-400',
            },
          }),
          { status: 400, headers: { 'Content-Type': 'application/json' } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            message: "If an unverified account with that email exists, we've sent a new verification link.",
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );

    renderAtRoute('/verify-email?token=expired-tok');

    expect(await screen.findByRole('alert')).toHaveTextContent(/invalid or has expired/i);

    await user.type(screen.getByLabelText(/need a new verification link/i), 'alice@example.com');
    await user.click(screen.getByRole('button', { name: /resend verification email/i }));

    expect(fetchSpy).toHaveBeenLastCalledWith(
      '/api/v1/auth/resend-verification',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ email: 'alice@example.com' }),
      }),
    );
    expect(await screen.findByRole('status')).toHaveTextContent(/new verification link/i);
  });
});
