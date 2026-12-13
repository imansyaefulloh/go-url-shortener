import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient, resetApiClientForTests } from '../lib/api';
import { AuthProvider } from '../lib/auth';
import { AppRoutes } from '../routes/AppRouter';

function renderAtRoute(initialEntry: string) {
  return render(
    <AuthProvider>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AppRoutes />
      </MemoryRouter>
    </AuthProvider>,
  );
}

describe('AuthPages', () => {
  beforeEach(() => {
    localStorage.clear();
    resetApiClientForTests();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('logs in and redirects to /dashboard on success', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          access_token: 'jwt-123',
          user: { id: 'user-1', email: 'alice@example.com' },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    vi.spyOn(apiClient, 'listLinks').mockResolvedValueOnce({
      ok: true,
      status: 200,
      data: { items: [], total: 0, limit: 10, offset: 0 },
    });

    renderAtRoute('/login');

    await user.type(screen.getByLabelText(/email/i), 'alice@example.com');
    await user.type(screen.getByLabelText(/password/i), 'supersecret123');
    await user.click(screen.getByRole('button', { name: /log in/i }));

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/login',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ email: 'alice@example.com', password: 'supersecret123' }),
      }),
    );
    expect(await screen.findByRole('heading', { name: /dashboard/i })).toBeInTheDocument();
  });

  it('shows API and network errors on login and disables submit while in flight', async () => {
    const user = userEvent.setup();
    let resolveLogin!: (value: Awaited<ReturnType<typeof apiClient.login>>) => void;
    const pending = new Promise<Awaited<ReturnType<typeof apiClient.login>>>((resolve) => {
      resolveLogin = resolve;
    });

    vi.spyOn(apiClient, 'login')
      .mockReturnValueOnce(pending)
      .mockRejectedValueOnce(new Error('Network down'));

    renderAtRoute('/login');

    await user.type(screen.getByLabelText(/email/i), 'alice@example.com');
    await user.type(screen.getByLabelText(/password/i), 'wrongpassword');
    const submitBtn = screen.getByRole('button', { name: /log in/i });
    await user.click(submitBtn);

    expect(submitBtn).toBeDisabled();
    resolveLogin({
      ok: false,
      status: 401,
      error: {
        code: 'INVALID_CREDENTIALS',
        message: 'Invalid email or password.',
        request_id: 'req-1',
      },
    });

    expect(await screen.findByRole('alert')).toHaveTextContent('Invalid email or password.');
    await waitFor(() => expect(submitBtn).not.toBeDisabled());

    await user.click(submitBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(/network error/i);
  });

  it('registers and shows check-your-email confirmation with resend action', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            message: 'Account created. Please check your email to verify your account.',
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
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

    renderAtRoute('/register');

    await user.type(screen.getByLabelText(/email/i), 'bob@example.com');
    await user.type(screen.getByLabelText(/password/i), 'supersecret123');
    await user.click(screen.getByRole('button', { name: /create account/i }));

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/register',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ email: 'bob@example.com', password: 'supersecret123' }),
      }),
    );
    expect(await screen.findByRole('heading', { name: /check your email/i })).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent(/check your email to verify/i);

    await user.click(screen.getByRole('button', { name: /resend verification email/i }));
    expect(fetchSpy).toHaveBeenLastCalledWith(
      '/api/v1/auth/resend-verification',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ email: 'bob@example.com' }),
      }),
    );
    expect(await screen.findByText(/new verification link/i)).toBeInTheDocument();
  });

  it('shows resend verification action when login returns EMAIL_NOT_VERIFIED', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: {
              code: 'EMAIL_NOT_VERIFIED',
              message: 'Please verify your email address before logging in.',
              request_id: 'req-403',
            },
          }),
          { status: 403, headers: { 'Content-Type': 'application/json' } },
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

    renderAtRoute('/login');

    await user.type(screen.getByLabelText(/email/i), 'bob@example.com');
    await user.type(screen.getByLabelText(/password/i), 'supersecret123');
    await user.click(screen.getByRole('button', { name: /log in/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/verify your email/i);
    const resendBtn = screen.getByRole('button', { name: /resend verification email/i });
    await user.click(resendBtn);
    expect(await screen.findByRole('status')).toHaveTextContent(/new verification link/i);
  });

  it('shows API and network errors on register', async () => {
    const user = userEvent.setup();
    vi.spyOn(apiClient, 'register')
      .mockResolvedValueOnce({
        ok: false,
        status: 409,
        error: {
          code: 'EMAIL_EXISTS',
          message: 'An account with this email already exists.',
          request_id: 'req-409',
        },
      })
      .mockRejectedValueOnce(new Error('Offline'));

    renderAtRoute('/register');

    await user.type(screen.getByLabelText(/email/i), 'bob@example.com');
    await user.type(screen.getByLabelText(/password/i), 'supersecret123');
    const submitBtn = screen.getByRole('button', { name: /create account/i });

    await user.click(submitBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent('An account with this email already exists.');

    await user.click(submitBtn);
    expect(await screen.findByRole('alert')).toHaveTextContent(/network error/i);
  });

  it.each(['/login', '/register', '/forgot-password'])(
    'redirects authenticated user from %s to /dashboard',
    async (guestPath) => {
      localStorage.setItem('has_session', '1');
      vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            access_token: 'jwt-restored',
            user: { id: 'user-1', email: 'alice@example.com' },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
      vi.spyOn(apiClient, 'listLinks').mockResolvedValueOnce({
        ok: true,
        status: 200,
        data: { items: [], total: 0, limit: 10, offset: 0 },
      });

      renderAtRoute(guestPath);

      expect(await screen.findByRole('heading', { name: /dashboard/i })).toBeInTheDocument();
    },
  );
});
