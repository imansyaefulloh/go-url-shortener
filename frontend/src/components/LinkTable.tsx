import { useState } from 'react';
import type { ShortLink } from '../lib/api';

interface LinkTableProps {
  links: ShortLink[];
  total: number;
  limit: number;
  offset: number;
  deletingId: string | null;
  onDelete: (id: string) => void;
  onPageChange: (nextOffset: number) => void;
}

export function LinkTable({
  links,
  total,
  limit,
  offset,
  deletingId,
  onDelete,
  onPageChange,
}: LinkTableProps) {
  const [copiedId, setCopiedId] = useState<string | null>(null);

  async function handleCopy(link: ShortLink) {
    try {
      await navigator.clipboard.writeText(link.short_url);
      setCopiedId(link.id);
    } catch {
      // Ignore clipboard permission errors.
    }
  }

  if (links.length === 0) {
    return (
      <div className="rounded-xl border border-slate-200 bg-white p-8 text-center text-sm text-slate-500">
        No links yet. Create your first short link above.
      </div>
    );
  }

  const start = offset + 1;
  const end = Math.min(offset + links.length, total);

  return (
    <div className="overflow-hidden rounded-xl border border-slate-200 bg-white shadow-sm">
      <div className="overflow-x-auto">
        <table className="min-w-full divide-y divide-slate-200 text-left text-sm">
          <thead className="bg-slate-50 text-xs font-semibold uppercase tracking-wide text-slate-600">
            <tr>
              <th className="px-4 py-3">Short URL</th>
              <th className="px-4 py-3">Destination</th>
              <th className="px-4 py-3">Clicks</th>
              <th className="px-4 py-3">Expires</th>
              <th className="px-4 py-3 text-right">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-200">
            {links.map((link) => (
              <tr key={link.id} className="hover:bg-slate-50">
                <td className="px-4 py-3 font-medium text-slate-900">
                  <div className="flex items-center gap-2">
                    <a
                      href={link.short_url}
                      target="_blank"
                      rel="noreferrer"
                      className="underline hover:text-slate-700"
                    >
                      {link.short_url}
                    </a>
                    <button
                      type="button"
                      onClick={() => handleCopy(link)}
                      className="rounded border border-slate-300 px-2 py-0.5 text-xs text-slate-700 hover:bg-slate-100"
                    >
                      {copiedId === link.id ? 'Copied!' : 'Copy'}
                    </button>
                  </div>
                </td>
                <td className="max-w-xs truncate px-4 py-3 text-slate-600" title={link.original_url}>
                  {link.original_url}
                </td>
                <td className="px-4 py-3 tabular-nums text-slate-900">{link.click_count}</td>
                <td className="px-4 py-3 text-slate-600">
                  {link.expires_at ? new Date(link.expires_at).toLocaleString() : 'Never'}
                </td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    disabled={deletingId === link.id}
                    onClick={() => onDelete(link.id)}
                    className="rounded border border-red-200 px-2.5 py-1 text-xs font-medium text-red-700 hover:bg-red-50 disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {deletingId === link.id ? 'Deleting...' : 'Delete'}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {total > 0 && (
        <div className="flex items-center justify-between border-t border-slate-200 bg-slate-50 px-4 py-3 text-xs text-slate-600">
          <span>
            Showing {start}–{end} of {total}
          </span>
          <div className="flex gap-2">
            <button
              type="button"
              disabled={offset === 0}
              onClick={() => onPageChange(Math.max(0, offset - limit))}
              className="rounded border border-slate-300 bg-white px-3 py-1 font-medium text-slate-700 hover:bg-slate-100 disabled:cursor-not-allowed disabled:opacity-50"
            >
              Previous
            </button>
            <button
              type="button"
              disabled={offset + limit >= total}
              onClick={() => onPageChange(offset + limit)}
              className="rounded border border-slate-300 bg-white px-3 py-1 font-medium text-slate-700 hover:bg-slate-100 disabled:cursor-not-allowed disabled:opacity-50"
            >
              Next
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
