import { useState } from 'react';
import type { ShortLink } from '../lib/api';
import { BarChartIcon, CheckIcon, CopyIcon, ExternalLinkIcon, LinkIcon, TrashIcon } from './Icons';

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
      <div className="rounded-2xl border border-dashed border-zinc-300 bg-white p-10 text-center">
        <div className="mx-auto mb-3 flex h-10 w-10 items-center justify-center rounded-xl border border-zinc-200 bg-zinc-50 text-zinc-500">
          <LinkIcon className="h-5 w-5" />
        </div>
        <p className="text-sm font-medium text-zinc-900">No links yet</p>
        <p className="mt-1 text-xs text-zinc-500">Create your first short link above to start tracking clicks.</p>
      </div>
    );
  }

  const start = offset + 1;
  const end = Math.min(offset + links.length, total);

  return (
    <div className="overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-xs">
      <div className="overflow-x-auto">
        <table className="min-w-full divide-y divide-zinc-200 text-left text-sm">
          <thead className="bg-zinc-50/80 text-xs font-medium uppercase tracking-wider text-zinc-500">
            <tr>
              <th className="px-4 py-3">Short URL</th>
              <th className="px-4 py-3">Destination</th>
              <th className="px-4 py-3">Clicks</th>
              <th className="px-4 py-3">Expires</th>
              <th className="px-4 py-3 text-right">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-zinc-100">
            {links.map((link) => {
              const isExpired = link.expires_at ? new Date(link.expires_at).getTime() <= Date.now() : false;
              return (
                <tr key={link.id} className="transition hover:bg-zinc-50/70">
                  <td className="px-4 py-3.5 font-medium text-zinc-950">
                    <div className="flex items-center gap-2">
                      <a
                        href={link.short_url}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 font-mono text-xs font-semibold text-zinc-950 underline decoration-zinc-300 underline-offset-4 hover:decoration-zinc-950"
                      >
                        <span>{link.short_url}</span>
                        <ExternalLinkIcon className="text-zinc-400" />
                      </a>
                      <button
                        type="button"
                        onClick={() => handleCopy(link)}
                        className="inline-flex items-center gap-1 rounded-md border border-zinc-200 bg-white px-2 py-0.5 text-xs font-medium text-zinc-700 transition hover:bg-zinc-100"
                      >
                        {copiedId === link.id ? (
                          <CheckIcon className="h-3 w-3 text-emerald-600" />
                        ) : (
                          <CopyIcon className="h-3 w-3" />
                        )}
                        {copiedId === link.id ? 'Copied!' : 'Copy'}
                      </button>
                    </div>
                  </td>
                  <td className="max-w-xs truncate px-4 py-3.5 text-xs text-zinc-600" title={link.original_url}>
                    {link.original_url}
                  </td>
                  <td className="px-4 py-3.5">
                    <span className="inline-flex items-center gap-1.5 rounded-full border border-zinc-200 bg-zinc-50 px-2.5 py-0.5 text-xs font-medium tabular-nums text-zinc-900">
                      <BarChartIcon className="h-3 w-3 text-zinc-500" />
                      {link.click_count}
                    </span>
                  </td>
                  <td className="px-4 py-3.5 text-xs">
                    {link.expires_at ? (
                      isExpired ? (
                        <span className="inline-flex rounded-full border border-red-200 bg-red-50 px-2 py-0.5 font-medium text-red-700">
                          Expired
                        </span>
                      ) : (
                        <span className="text-zinc-600">{new Date(link.expires_at).toLocaleString()}</span>
                      )
                    ) : (
                      <span className="text-zinc-400">Never</span>
                    )}
                  </td>
                  <td className="px-4 py-3.5 text-right">
                    <button
                      type="button"
                      disabled={deletingId === link.id}
                      onClick={() => onDelete(link.id)}
                      className="inline-flex items-center gap-1 rounded-lg border border-red-200 bg-white px-2.5 py-1 text-xs font-medium text-red-600 transition hover:bg-red-50 disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <TrashIcon />
                      {deletingId === link.id ? 'Deleting...' : 'Delete'}
                    </button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {total > 0 && (
        <div className="flex items-center justify-between border-t border-zinc-200 bg-zinc-50/70 px-4 py-3 text-xs text-zinc-600">
          <span className="tabular-nums">
            Showing {start}–{end} of {total}
          </span>
          <div className="flex gap-2">
            <button
              type="button"
              disabled={offset === 0}
              onClick={() => onPageChange(Math.max(0, offset - limit))}
              className="rounded-lg border border-zinc-200 bg-white px-3 py-1 font-medium text-zinc-700 transition hover:bg-zinc-100 disabled:cursor-not-allowed disabled:opacity-50"
            >
              Previous
            </button>
            <button
              type="button"
              disabled={offset + limit >= total}
              onClick={() => onPageChange(offset + limit)}
              className="rounded-lg border border-zinc-200 bg-white px-3 py-1 font-medium text-zinc-700 transition hover:bg-zinc-100 disabled:cursor-not-allowed disabled:opacity-50"
            >
              Next
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
