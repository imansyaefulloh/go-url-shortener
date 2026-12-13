import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { resetApiClientForTests } from '../lib/api';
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

describe('PasswordResetPages', () => {
  beforeEach(() => {
    localStorage.clear();
    resetApiClientForTests();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows Forgot password? link on LoginPage', () => {
    renderAtRoute('/login');
    const link = screen.getByRole('link', { name: /forgot password\?/i });
    expect(link).toHaveAttribute('href', '/forgot-password');
  });

  it('submits ForgotPasswordPage and renders confirmation state', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          message: "If an account with that email exists, we've sent a password reset link.",
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    renderAtRoute('/forgot-password');

    await user.type(screen.getByLabelText(/email/i), 'alice@example.com');
    await user.click(screen.getByRole('button', { name: /send reset link/i }));

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/forgot-password',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ email: 'alice@example.com' }),
      }),
    );
    expect(await screen.findByRole('status')).toHaveTextContent(/sent a password reset link/i);
  });

  it('shows missing token notice on ResetPasswordPage when token is absent', () => {
    renderAtRoute('/reset-password');
    expect(screen.getByRole('alert')).toHaveTextContent(/missing a token/i);
    expect(screen.getByRole('link', { name: /request a new reset link/i })).toHaveAttribute('href', '/forgot-password');
  });

  it('validates password match and submits ResetPasswordPage successfully', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          message: 'Password has been reset successfully. You can now log in.',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    renderAtRoute('/reset-password?token=reset-tok-123');

    await user.type(screen.getByLabelText(/^new password$/i), 'new-password-123');
    await user.type(screen.getByLabelText(/confirm new password/i), 'mismatch-123');
    await user.click(screen.getByRole('button', { name: /reset password/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/passwords do not match/i);
    expect(fetchSpy).not.toHaveBeenCalled();

    await user.clear(screen.getByLabelText(/confirm new password/i));
    await user.type(screen.getByLabelText(/confirm new password/i), 'new-password-123');
    await user.click(screen.getByRole('button', { name: /reset password/i }));

    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/reset-password',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ token: 'reset-tok-123', new_password: 'new-password-123' }),
      }),
    );
    expect(await screen.findByRole('status')).toHaveTextContent(/password has been reset successfully/i);
  });

  it('displays server error on invalid or expired reset token', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          error: {
            code: 'INVALID_RESET_TOKEN',
            message: 'Reset link is invalid or has expired.',
            request_id: 'req-99',
          },
        }),
        { status: 400, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    renderAtRoute('/reset-password?token=expired-tok');

    await user.type(screen.getByLabelText(/^new password$/i), 'new-password-123');
    await user.type(screen.getByLabelText(/confirm new password/i), 'new-password-123');
    await user.click(screen.getByRole('button', { name: /reset password/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/invalid or has expired/i);
  });
});
