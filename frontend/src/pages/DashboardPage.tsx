import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router';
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

  return (
    <section className="space-y-8">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h1 className="text-2xl font-bold text-slate-900">Dashboard</h1>
          {user && <p className="text-sm text-slate-600">{user.email}</p>}
        </div>
        <button
          type="button"
          onClick={handleLogout}
          className="self-start rounded-lg border border-slate-300 bg-white px-4 py-2 text-sm font-medium text-slate-700 hover:bg-slate-100"
        >
          Log out
        </button>
      </div>

      <form onSubmit={handleCreate} className="space-y-4 rounded-xl border border-slate-200 bg-white p-5 shadow-sm">
        <h2 className="text-base font-semibold text-slate-900">Create a short link</h2>
        <div className="grid gap-4 sm:grid-cols-3">
          <div className="space-y-1 sm:col-span-3">
            <label htmlFor="dash-url" className="block text-sm font-medium text-slate-700">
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
              className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-slate-900 focus:outline-none"
            />
          </div>

          <div className="space-y-1">
            <label htmlFor="dash-alias" className="block text-sm font-medium text-slate-700">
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
              className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-slate-900 focus:outline-none"
            />
          </div>

          <div className="space-y-1">
            <label htmlFor="dash-expires" className="block text-sm font-medium text-slate-700">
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
              className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-slate-900 focus:outline-none"
            />
          </div>

          <div className="flex items-end">
            <button
              type="submit"
              disabled={isSubmitting}
              className="w-full rounded-lg bg-slate-900 px-4 py-2 text-sm font-medium text-white hover:bg-slate-800 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {isSubmitting ? 'Creating...' : 'Create link'}
            </button>
          </div>
        </div>

        {formError && (
          <p role="alert" className="text-sm text-red-600">
            {formError}
          </p>
        )}
      </form>

      <div className="space-y-3">
        <h2 className="text-base font-semibold text-slate-900">Your links</h2>
        {listError && (
          <p role="alert" className="text-sm text-red-600">
            {listError}
          </p>
        )}
        {isLoading ? (
          <div className="rounded-xl border border-slate-200 bg-white p-6 text-center text-sm text-slate-500">
            Loading links...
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
