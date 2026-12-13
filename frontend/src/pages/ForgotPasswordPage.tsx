import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import { AlertCircleIcon, BrandMark, CheckIcon } from '../components/Icons';
import { apiClient } from '../lib/api';

export function ForgotPasswordPage() {
  const [email, setEmail] = useState('');
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [successMessage, setSuccessMessage] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (isSubmitting) return;
    setError(null);
    setIsSubmitting(true);
    try {
      const res = await apiClient.forgotPassword(email.trim());
      if (!res.ok) {
        setError(res.error.message);
        return;
      }
      setSuccessMessage(res.data.message);
    } catch {
      setError('Network error. Please try again.');
    } finally {
      setIsSubmitting(false);
    }
  }

  return (
    <section className="mx-auto max-w-md py-4">
      <div className="space-y-6 rounded-2xl border border-zinc-200 bg-white p-6 shadow-xs sm:p-8">
        <div className="space-y-2">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-zinc-950 text-white">
            <BrandMark className="h-4 w-4" />
          </div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-950">Reset your password</h1>
          <p className="text-sm text-zinc-600">
            Enter your account email and we&apos;ll send you a one-time reset link.
          </p>
        </div>

        {successMessage ? (
          <div className="space-y-4">
            <div
              role="status"
              className="flex items-start gap-2.5 rounded-lg border border-emerald-200 bg-emerald-50 px-3.5 py-3 text-sm text-emerald-800"
            >
              <CheckIcon className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" />
              <span>{successMessage}</span>
            </div>
            <div className="flex flex-col gap-2.5 pt-1">
              <Link
                to="/login"
                className="w-full rounded-lg bg-zinc-950 px-4 py-2.5 text-center text-sm font-medium text-white transition hover:bg-zinc-800 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950"
              >
                Back to log in
              </Link>
              <button
                type="button"
                onClick={() => {
                  setSuccessMessage(null);
                  setEmail('');
                }}
                className="w-full rounded-lg border border-zinc-200 bg-white px-4 py-2 text-sm font-medium text-zinc-700 transition hover:bg-zinc-50"
              >
                Send to a different email
              </button>
            </div>
          </div>
        ) : (
          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor="forgot-email" className="block text-sm font-medium text-zinc-800">
                Email
              </label>
              <input
                id="forgot-email"
                type="email"
                required
                autoComplete="email"
                placeholder="you@example.com"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-950 placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
              />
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
              {isSubmitting ? 'Sending link...' : 'Send reset link'}
            </button>
          </form>
        )}

        <p className="border-t border-zinc-100 pt-4 text-center text-sm text-zinc-600">
          Remembered your password?{' '}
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
