import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import { apiClient, generateUUID, type ShortLink } from '../lib/api';

export function HomePage() {
  const [url, setUrl] = useState('');
  const [idempotencyKey, setIdempotencyKey] = useState(() => generateUUID());
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [createdLink, setCreatedLink] = useState<ShortLink | null>(null);
  const [copied, setCopied] = useState(false);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (isSubmitting) return;
    setError(null);
    setIsSubmitting(true);
    try {
      const res = await apiClient.shorten({ original_url: url.trim() }, idempotencyKey);
      if (!res.ok) {
        setError(res.error.message);
        return;
      }
      setCreatedLink(res.data);
      setCopied(false);
      setUrl('');
      setIdempotencyKey(generateUUID());
    } catch {
      setError('Network error. Please try again.');
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleCopy() {
    if (!createdLink) return;
    try {
      await navigator.clipboard.writeText(createdLink.short_url);
      setCopied(true);
    } catch {
      setError('Failed to copy link to clipboard.');
    }
  }

  return (
    <section className="mx-auto max-w-2xl space-y-6">
      <div className="space-y-2">
        <h1 className="text-3xl font-bold tracking-tight text-slate-900">
          Shorten a link in seconds
        </h1>
        <p className="text-sm text-slate-600">
          Anonymous links expire automatically after 7 days.{' '}
          <Link to="/register" className="font-medium text-slate-900 underline hover:text-slate-700">
            Create an account
          </Link>{' '}
          or{' '}
          <Link to="/login" className="font-medium text-slate-900 underline hover:text-slate-700">
            log in
          </Link>{' '}
          for custom aliases, custom expiration, and click analytics.
        </p>
      </div>

      <form onSubmit={handleSubmit} className="space-y-3 rounded-xl border border-slate-200 bg-white p-5 shadow-sm">
        <div className="flex flex-col gap-3 sm:flex-row">
          <input
            type="url"
            required
            aria-label="Destination URL"
            value={url}
            onChange={(e) => {
              setUrl(e.target.value);
              setIdempotencyKey(generateUUID());
            }}
            placeholder="https://example.com/very/long/url"
            className="flex-1 rounded-lg border border-slate-300 px-4 py-2.5 text-sm focus:border-slate-900 focus:outline-none"
          />
          <button
            type="submit"
            disabled={isSubmitting}
            className="rounded-lg bg-slate-900 px-5 py-2.5 text-sm font-medium text-white hover:bg-slate-800 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {isSubmitting ? 'Shortening...' : 'Shorten'}
          </button>
        </div>

        {error && (
          <p role="alert" className="text-sm text-red-600">
            {error}
          </p>
        )}
      </form>

      {createdLink && (
        <div className="flex flex-col gap-3 rounded-xl border border-emerald-200 bg-emerald-50 p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <p className="text-xs font-medium uppercase tracking-wide text-emerald-800">
              Your short link
            </p>
            <a
              href={createdLink.short_url}
              target="_blank"
              rel="noreferrer"
              className="block truncate text-sm font-semibold text-emerald-950 underline"
            >
              {createdLink.short_url}
            </a>
          </div>
          <button
            type="button"
            onClick={handleCopy}
            className="shrink-0 rounded-lg border border-emerald-300 bg-white px-4 py-2 text-sm font-medium text-emerald-900 hover:bg-emerald-100"
          >
            {copied ? 'Copied!' : 'Copy'}
          </button>
        </div>
      )}
    </section>
  );
}
