import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import { AlertCircleIcon, BrandMark, CheckIcon, EyeIcon, EyeOffIcon } from '../components/Icons';
import { apiClient } from '../lib/api';
import { useAuth } from '../lib/auth';

export function RegisterPage() {
  const { register } = useAuth();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [isResending, setIsResending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [pendingMessage, setPendingMessage] = useState<string | null>(null);
  const [resendMessage, setResendMessage] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (isSubmitting) return;
    setError(null);
    setResendMessage(null);
    setIsSubmitting(true);
    try {
      const normalized = email.trim();
      const res = await register(normalized, password);
      if (!res.ok) {
        setError(res.error.message);
        return;
      }
      setEmail(normalized);
      setPendingMessage(res.data.message);
    } catch {
      setError('Network error. Please try again.');
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleResend() {
    if (isResending || !email.trim()) return;
    setError(null);
    setResendMessage(null);
    setIsResending(true);
    try {
      const res = await apiClient.resendVerification(email.trim());
      if (!res.ok) {
        setError(res.error.message);
        return;
      }
      setResendMessage(res.data.message);
    } catch {
      setError('Network error. Please try again.');
    } finally {
      setIsResending(false);
    }
  }

  return (
    <section className="mx-auto max-w-md py-4">
      <div className="space-y-6 rounded-2xl border border-zinc-200 bg-white p-6 shadow-xs sm:p-8">
        <div className="space-y-2">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-zinc-950 text-white">
            <BrandMark className="h-4 w-4" />
          </div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-950">
            {pendingMessage ? 'Check your email' : 'Create account'}
          </h1>
          <p className="text-sm text-zinc-600">
            {pendingMessage
              ? `We sent a verification link to ${email}.`
              : 'Save links, customize aliases, and track clicks.'}
          </p>
        </div>

        {pendingMessage ? (
          <div className="space-y-4">
            <div
              role="status"
              className="flex items-start gap-2.5 rounded-lg border border-emerald-200 bg-emerald-50 px-3.5 py-3 text-sm text-emerald-800"
            >
              <CheckIcon className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" />
              <span>{pendingMessage}</span>
            </div>

            {resendMessage && (
              <p className="text-xs font-medium text-zinc-600">{resendMessage}</p>
            )}

            {error && (
              <div
                role="alert"
                className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs font-medium text-red-700"
              >
                <AlertCircleIcon className="h-4 w-4 shrink-0" />
                <span>{error}</span>
              </div>
            )}

            <button
              type="button"
              onClick={handleResend}
              disabled={isResending}
              className="w-full rounded-lg border border-zinc-300 bg-white px-4 py-2.5 text-sm font-medium text-zinc-800 transition hover:bg-zinc-50 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {isResending ? 'Sending...' : 'Resend verification email'}
            </button>

            <Link
              to="/login"
              className="block w-full rounded-lg bg-zinc-950 px-4 py-2.5 text-center text-sm font-medium text-white transition hover:bg-zinc-800"
            >
              Back to log in
            </Link>
          </div>
        ) : (
          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor="register-email" className="block text-sm font-medium text-zinc-800">
                Email
              </label>
              <input
                id="register-email"
                type="email"
                required
                autoComplete="email"
                placeholder="you@example.com"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-950 placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
              />
            </div>

            <div className="space-y-1.5">
              <label htmlFor="register-password" className="block text-sm font-medium text-zinc-800">
                Password
              </label>
              <div className="relative">
                <input
                  id="register-password"
                  type={showPassword ? 'text' : 'password'}
                  required
                  minLength={8}
                  autoComplete="new-password"
                  placeholder="At least 8 characters"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  className="w-full rounded-lg border border-zinc-300 bg-white py-2 pr-10 pl-3 text-sm text-zinc-950 placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
                />
                <button
                  type="button"
                  aria-label={showPassword ? 'Hide input' : 'Reveal input'}
                  aria-pressed={showPassword}
                  onClick={() => setShowPassword((prev) => !prev)}
                  className="absolute inset-y-0 right-0 flex items-center px-3 text-zinc-400 hover:text-zinc-700"
                >
                  {showPassword ? <EyeOffIcon /> : <EyeIcon />}
                </button>
              </div>
              <p className="text-xs text-zinc-500">At least 8 characters.</p>
            </div>

            {error && (
              <div
                role="alert"
                className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs font-medium text-red-700"
              >
                <AlertCircleIcon className="h-4 w-4 shrink-0" />
                <span>{error}</span>
              </div>
            )}

            <button
              type="submit"
              disabled={isSubmitting}
              className="w-full rounded-lg bg-zinc-950 px-4 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {isSubmitting ? 'Creating account...' : 'Create account'}
            </button>
          </form>
        )}

        <p className="border-t border-zinc-100 pt-4 text-center text-sm text-zinc-600">
          Already have an account?{' '}
          <Link
            to="/login"
            className="font-medium text-zinc-950 underline decoration-zinc-300 underline-offset-4 hover:decoration-zinc-950"
          >
            Log in
          </Link>
        </p>
      </div>
    </section>
  );
}
