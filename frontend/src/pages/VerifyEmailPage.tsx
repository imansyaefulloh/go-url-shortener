import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { AlertCircleIcon, BrandMark, CheckIcon } from '../components/Icons';
import { apiClient, type ApiResult, type AuthResponse } from '../lib/api';

export function VerifyEmailPage() {
  const [searchParams] = useSearchParams();
  const navigate = useNavigate();
  const token = (searchParams.get('token') ?? '').trim();

  const verifyPromiseRef = useRef<{ token: string; promise: Promise<ApiResult<AuthResponse>> } | null>(null);
  const [status, setStatus] = useState<'verifying' | 'error' | 'missing'>(() =>
    token ? 'verifying' : 'missing',
  );
  const [error, setError] = useState<string | null>(null);
  const [resendEmail, setResendEmail] = useState('');
  const [isResending, setIsResending] = useState(false);
  const [resendMessage, setResendMessage] = useState<string | null>(null);
  const [resendError, setResendError] = useState<string | null>(null);

  useEffect(() => {
    if (!token) {
      setStatus('missing');
      return;
    }
    if (verifyPromiseRef.current?.token !== token) {
      verifyPromiseRef.current = {
        token,
        promise: apiClient.verifyEmail(token),
      };
    }

    let cancelled = false;
    setStatus('verifying');
    setError(null);

    void verifyPromiseRef.current.promise
      .then((res) => {
        if (cancelled) return;
        if (!res.ok) {
          setStatus('error');
          setError(res.error.message);
          return;
        }
        navigate('/dashboard', { replace: true });
      })
      .catch(() => {
        if (cancelled) return;
        setStatus('error');
        setError('Network error. Please try again.');
      });

    return () => {
      cancelled = true;
    };
  }, [navigate, token]);

  async function handleResend(e: FormEvent) {
    e.preventDefault();
    if (isResending || !resendEmail.trim()) return;
    setResendError(null);
    setResendMessage(null);
    setIsResending(true);
    try {
      const res = await apiClient.resendVerification(resendEmail.trim());
      if (!res.ok) {
        setResendError(res.error.message);
        return;
      }
      setResendMessage(res.data.message);
    } catch {
      setResendError('Network error. Please try again.');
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
          <h1 className="text-2xl font-bold tracking-tight text-zinc-950">Email verification</h1>
          <p className="text-sm text-zinc-600">
            {status === 'verifying'
              ? 'Activating your account and signing you in...'
              : 'Confirm your email address to activate your account.'}
          </p>
        </div>

        {status === 'verifying' && (
          <div
            role="status"
            className="flex items-center gap-3 rounded-lg border border-zinc-200 bg-zinc-50 px-3.5 py-3 text-sm text-zinc-700"
          >
            <span className="h-4 w-4 animate-spin rounded-full border-2 border-zinc-300 border-t-zinc-950" />
            <span>Verifying your email...</span>
          </div>
        )}

        {status === 'missing' && (
          <div className="space-y-4">
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-red-200 bg-red-50 px-3.5 py-3 text-sm text-red-700"
            >
              <AlertCircleIcon className="mt-0.5 h-4 w-4 shrink-0" />
              <span>This verification link is missing a token or is invalid.</span>
            </div>
            <div className="flex gap-3">
              <Link
                to="/login"
                className="flex-1 rounded-lg bg-zinc-950 px-4 py-2.5 text-center text-sm font-medium text-white transition hover:bg-zinc-800"
              >
                Log in
              </Link>
              <Link
                to="/register"
                className="flex-1 rounded-lg border border-zinc-300 bg-white px-4 py-2.5 text-center text-sm font-medium text-zinc-800 transition hover:bg-zinc-50"
              >
                Register
              </Link>
            </div>
          </div>
        )}

        {status === 'error' && (
          <div className="space-y-4">
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-red-200 bg-red-50 px-3.5 py-3 text-sm text-red-700"
            >
              <AlertCircleIcon className="mt-0.5 h-4 w-4 shrink-0" />
              <span>{error ?? 'Verification link is invalid or has expired.'}</span>
            </div>

            <form onSubmit={handleResend} className="space-y-3 border-t border-zinc-100 pt-4">
              <label htmlFor="resend-email" className="block text-sm font-medium text-zinc-800">
                Need a new verification link?
              </label>
              <input
                id="resend-email"
                type="email"
                required
                autoComplete="email"
                placeholder="you@example.com"
                value={resendEmail}
                onChange={(e) => setResendEmail(e.target.value)}
                className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-950 placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
              />
              {resendMessage && (
                <div
                  role="status"
                  className="flex items-start gap-2 rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs font-medium text-emerald-800"
                >
                  <CheckIcon className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" />
                  <span>{resendMessage}</span>
                </div>
              )}
              {resendError && (
                <p className="text-xs font-medium text-red-700">{resendError}</p>
              )}
              <button
                type="submit"
                disabled={isResending}
                className="w-full rounded-lg bg-zinc-950 px-4 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 disabled:cursor-not-allowed disabled:opacity-50"
              >
                {isResending ? 'Sending...' : 'Resend verification email'}
              </button>
            </form>

            <p className="text-center text-sm text-zinc-600">
              Already verified?{' '}
              <Link
                to="/login"
                className="font-medium text-zinc-950 underline decoration-zinc-300 underline-offset-4 hover:decoration-zinc-950"
              >
                Log in
              </Link>
            </p>
          </div>
        )}
      </div>
    </section>
  );
}
