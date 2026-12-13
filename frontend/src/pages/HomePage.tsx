import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import {
  AlertCircleIcon,
  BarChartIcon,
  CheckIcon,
  CopyIcon,
  ExternalLinkIcon,
  LinkIcon,
  ShieldIcon,
  ZapIcon,
} from '../components/Icons';
import { apiClient, generateUUID, type ShortLink } from '../lib/api';

const FEATURES = [
  {
    title: 'Edge-Cached Redirects',
    description: 'Sub-20ms Redis cache-aside lookups with singleflight miss coalescing.',
    icon: ZapIcon,
  },
  {
    title: 'Custom Aliases & Expiry',
    description: 'Reserve branded short codes and schedule automatic link expiration.',
    icon: ShieldIcon,
  },
  {
    title: 'Write-Behind Analytics',
    description: 'Non-blocking click counting buffered in Redis and flushed to PostgreSQL.',
    icon: BarChartIcon,
  },
];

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
    <div className="mx-auto max-w-3xl space-y-12">
      <section className="space-y-6 text-center">
        <div className="inline-flex items-center gap-2 rounded-full border border-zinc-200 bg-white px-3 py-1 text-xs font-medium text-zinc-700 shadow-2xs">
          <span className="h-2 w-2 rounded-full bg-emerald-500" aria-hidden="true" />
          Sub-20ms Redis-cached redirects
        </div>

        <div className="space-y-3">
          <h1 className="text-3xl font-bold tracking-tight text-zinc-950 sm:text-5xl">
            Shorten links. Track every click.
          </h1>
          <p className="mx-auto max-w-xl text-sm leading-relaxed text-zinc-600 sm:text-base">
            Anonymous links expire automatically after 7 days.{' '}
            <Link
              to="/register"
              className="font-medium text-zinc-950 underline decoration-zinc-300 underline-offset-4 transition hover:decoration-zinc-950"
            >
              Create an account
            </Link>{' '}
            or{' '}
            <Link
              to="/login"
              className="font-medium text-zinc-950 underline decoration-zinc-300 underline-offset-4 transition hover:decoration-zinc-950"
            >
              log in
            </Link>{' '}
            for custom aliases, custom expiration, and click analytics.
          </p>
        </div>

        <form
          onSubmit={handleSubmit}
          className="mx-auto max-w-2xl rounded-2xl border border-zinc-200 bg-white p-2 shadow-xs transition focus-within:border-zinc-400"
        >
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <div className="relative flex flex-1 items-center">
              <LinkIcon className="pointer-events-none absolute left-3.5 h-4 w-4 text-zinc-400" />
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
                className="w-full rounded-xl bg-transparent py-2.5 pr-3 pl-10 text-sm text-zinc-950 placeholder:text-zinc-400 focus:outline-none"
              />
            </div>
            <button
              type="submit"
              disabled={isSubmitting}
              className="shrink-0 rounded-xl bg-zinc-950 px-5 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {isSubmitting ? 'Shortening...' : 'Shorten'}
            </button>
          </div>

          {error && (
            <div
              role="alert"
              className="mt-2 flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-left text-xs font-medium text-red-700"
            >
              <AlertCircleIcon className="h-4 w-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}
        </form>

        {createdLink && (
          <div className="mx-auto max-w-2xl rounded-2xl border border-emerald-200 bg-white p-4 text-left shadow-xs">
            <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div className="min-w-0 space-y-1">
                <div className="flex items-center gap-2">
                  <span className="inline-flex items-center gap-1 rounded-full bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700">
                    <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
                    Ready
                  </span>
                  <span className="text-xs text-zinc-500">Expires in 7 days</span>
                </div>
                <a
                  href={createdLink.short_url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex max-w-full items-center gap-1.5 truncate font-mono text-sm font-semibold text-zinc-950 underline decoration-zinc-300 underline-offset-4 hover:decoration-zinc-950"
                >
                  <span className="truncate">{createdLink.short_url}</span>
                  <ExternalLinkIcon className="shrink-0 text-zinc-400" />
                </a>
                <p className="truncate text-xs text-zinc-500">{createdLink.original_url}</p>
              </div>
              <button
                type="button"
                onClick={handleCopy}
                className="inline-flex shrink-0 items-center justify-center gap-1.5 rounded-xl border border-zinc-200 bg-zinc-50 px-3.5 py-2 text-xs font-medium text-zinc-900 transition hover:bg-zinc-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950"
              >
                {copied ? <CheckIcon className="h-3.5 w-3.5 text-emerald-600" /> : <CopyIcon className="h-3.5 w-3.5" />}
                {copied ? 'Copied!' : 'Copy'}
              </button>
            </div>
          </div>
        )}
      </section>

      <section aria-label="Platform capabilities" className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        {FEATURES.map((feature) => {
          const Icon = feature.icon;
          return (
            <div
              key={feature.title}
              className="rounded-xl border border-zinc-200 bg-white p-5 transition hover:border-zinc-300"
            >
              <div className="mb-3 flex h-8 w-8 items-center justify-center rounded-lg border border-zinc-200 bg-zinc-50 text-zinc-700">
                <Icon className="h-4 w-4" />
              </div>
              <h2 className="text-sm font-semibold text-zinc-950">{feature.title}</h2>
              <p className="mt-1 text-xs leading-relaxed text-zinc-600">{feature.description}</p>
            </div>
          );
        })}
      </section>
    </div>
  );
}
