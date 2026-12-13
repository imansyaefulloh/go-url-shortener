import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router';
import { AlertCircleIcon, LogOutIcon } from '../components/Icons';
import { LinkTable } from '../components/LinkTable';
import { apiClient, generateUUID, type CreateLinkPayload, type ShortLink } from '../lib/api';
import { useAuth } from '../lib/auth';

const PAGE_LIMIT = 10;

export function DashboardPage() {
  const { user, logout } = useAuth();
  const navigate = useNavigate();

  const [originalUrl, setOriginalUrl] = useState('');
  const [customAlias, setCustomAlias] = useState('');
  const [expiresAt, setExpiresAt] = useState('');
  const [idempotencyKey, setIdempotencyKey] = useState(() => generateUUID());
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const [links, setLinks] = useState<ShortLink[]>([]);
  const [total, setTotal] = useState(0);
  const [offset, setOffset] = useState(0);
  const [isLoading, setIsLoading] = useState(true);
  const [listError, setListError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const fetchLinks = useCallback(async (targetOffset: number) => {
    setIsLoading(true);
    setListError(null);
    try {
      const res = await apiClient.listLinks(PAGE_LIMIT, targetOffset);
      if (!res.ok) {
        setListError(res.error.message);
        return;
      }
      setLinks(res.data.items);
      setTotal(res.data.total);
    } catch {
      setListError('Failed to load links.');
    } finally {
      setIsLoading(false);
    }
  }, []);

  useEffect(() => {
    void fetchLinks(offset);
  }, [fetchLinks, offset]);

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    if (isSubmitting) return;
    setFormError(null);
    setIsSubmitting(true);

    const payload: CreateLinkPayload = {
      original_url: originalUrl.trim(),
    };
    const trimmedAlias = customAlias.trim();
    if (trimmedAlias) {
      payload.custom_alias = trimmedAlias;
    }
    if (expiresAt) {
      payload.expires_at = new Date(expiresAt).toISOString();
    }

    try {
      const res = await apiClient.shorten(payload, idempotencyKey);
      if (!res.ok) {
        setFormError(res.error.message);
        return;
      }
      setOriginalUrl('');
      setCustomAlias('');
      setExpiresAt('');
      setIdempotencyKey(generateUUID());
      if (offset !== 0) {
        setOffset(0);
      } else {
        await fetchLinks(0);
      }
    } catch {
      setFormError('Network error. Please try again.');
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleDelete(id: string) {
    setDeletingId(id);
    setListError(null);
    try {
      const res = await apiClient.deleteLink(id);
      if (!res.ok) {
        setListError(res.error.message);
        return;
      }
      if (links.length === 1 && offset > 0) {
        setOffset(Math.max(0, offset - PAGE_LIMIT));
      } else {
        await fetchLinks(offset);
      }
    } catch {
      setListError('Failed to delete link.');
    } finally {
      setDeletingId(null);
    }
  }

  async function handleLogout() {
    await logout();
    navigate('/login', { replace: true });
  }

  const pageClicks = links.reduce((sum, item) => sum + item.click_count, 0);
  const activeCount = links.filter(
    (item) => !item.expires_at || new Date(item.expires_at).getTime() > Date.now(),
  ).length;

  return (
    <section className="space-y-8">
      <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-950">Dashboard</h1>
          {user && <p className="mt-0.5 text-sm text-zinc-600">{user.email}</p>}
        </div>
        <button
          type="button"
          onClick={handleLogout}
          className="inline-flex items-center gap-2 self-start rounded-lg border border-zinc-200 bg-white px-3.5 py-2 text-sm font-medium text-zinc-700 shadow-2xs transition hover:bg-zinc-50 hover:text-zinc-950"
        >
          <LogOutIcon />
          Log out
        </button>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <div className="rounded-2xl border border-zinc-200 bg-white p-4 shadow-2xs">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-500">Total links</p>
          <p className="mt-1 text-2xl font-bold tabular-nums text-zinc-950">{total}</p>
        </div>
        <div className="rounded-2xl border border-zinc-200 bg-white p-4 shadow-2xs">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-500">Clicks (this page)</p>
          <p className="mt-1 text-2xl font-bold tabular-nums text-zinc-950">{pageClicks}</p>
        </div>
        <div className="rounded-2xl border border-zinc-200 bg-white p-4 shadow-2xs">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-500">Active (this page)</p>
          <p className="mt-1 text-2xl font-bold tabular-nums text-zinc-950">{activeCount}</p>
        </div>
      </div>

      <form
        onSubmit={handleCreate}
        className="space-y-4 rounded-2xl border border-zinc-200 bg-white p-5 shadow-xs sm:p-6"
      >
        <div className="flex items-center justify-between">
          <h2 className="text-base font-semibold text-zinc-950">Create a short link</h2>
          <span className="text-xs text-zinc-500">Idempotent &amp; Redis-cached</span>
        </div>

        <div className="grid gap-4 sm:grid-cols-3">
          <div className="space-y-1.5 sm:col-span-3">
            <label htmlFor="dash-url" className="block text-sm font-medium text-zinc-800">
              Destination URL
            </label>
            <input
              id="dash-url"
              type="url"
              required
              value={originalUrl}
              onChange={(e) => {
                setOriginalUrl(e.target.value);
                setIdempotencyKey(generateUUID());
              }}
              placeholder="https://example.com/very/long/url"
              className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-950 placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
            />
          </div>

          <div className="space-y-1.5">
            <label htmlFor="dash-alias" className="block text-sm font-medium text-zinc-800">
              Custom alias (optional)
            </label>
            <input
              id="dash-alias"
              type="text"
              value={customAlias}
              onChange={(e) => {
                setCustomAlias(e.target.value);
                setIdempotencyKey(generateUUID());
              }}
              placeholder="my-link"
              className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 font-mono text-sm text-zinc-950 placeholder:font-sans placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
            />
          </div>

          <div className="space-y-1.5">
            <label htmlFor="dash-expires" className="block text-sm font-medium text-zinc-800">
              Expires at (optional)
            </label>
            <input
              id="dash-expires"
              type="datetime-local"
              value={expiresAt}
              onChange={(e) => {
                setExpiresAt(e.target.value);
                setIdempotencyKey(generateUUID());
              }}
              className="w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-950 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 focus:outline-none"
            />
          </div>

          <div className="flex items-end">
            <button
              type="submit"
              disabled={isSubmitting}
              className="w-full rounded-lg bg-zinc-950 px-4 py-2 text-sm font-medium text-white transition hover:bg-zinc-800 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {isSubmitting ? 'Creating...' : 'Create link'}
            </button>
          </div>
        </div>

        {formError && (
          <div
            role="alert"
            className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs font-medium text-red-700"
          >
            <AlertCircleIcon className="h-4 w-4 shrink-0" />
            <span>{formError}</span>
          </div>
        )}
      </form>

      <div className="space-y-3">
        <h2 className="text-base font-semibold text-zinc-950">Your links</h2>
        {listError && (
          <div
            role="alert"
            className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs font-medium text-red-700"
          >
            <AlertCircleIcon className="h-4 w-4 shrink-0" />
            <span>{listError}</span>
          </div>
        )}
        {isLoading ? (
          <div
            role="status"
            aria-busy="true"
            aria-label="Loading links"
            className="space-y-2 rounded-2xl border border-zinc-200 bg-white p-5 shadow-xs"
          >
            <div className="h-8 animate-pulse rounded-lg bg-zinc-100" />
            <div className="h-8 animate-pulse rounded-lg bg-zinc-100" />
            <div className="h-8 animate-pulse rounded-lg bg-zinc-100" />
          </div>
        ) : (
          <LinkTable
            links={links}
            total={total}
            limit={PAGE_LIMIT}
            offset={offset}
            deletingId={deletingId}
            onDelete={handleDelete}
            onPageChange={setOffset}
          />
        )}
      </div>
    </section>
  );
}
