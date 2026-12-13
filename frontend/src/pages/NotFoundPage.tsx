import { Link } from 'react-router';
import { LinkIcon } from '../components/Icons';

export function NotFoundPage() {
  return (
    <section className="mx-auto max-w-md py-12 text-center">
      <div className="rounded-2xl border border-zinc-200 bg-white p-8 shadow-xs">
        <div className="mx-auto mb-4 flex h-11 w-11 items-center justify-center rounded-xl border border-zinc-200 bg-zinc-50 text-zinc-700">
          <LinkIcon className="h-5 w-5" />
        </div>
        <span className="inline-block rounded-full border border-zinc-200 bg-zinc-100 px-2.5 py-0.5 font-mono text-xs font-medium text-zinc-700">
          404
        </span>
        <h1 className="mt-3 text-2xl font-bold tracking-tight text-zinc-950">Page not found</h1>
        <p className="mt-2 text-sm leading-relaxed text-zinc-600">
          The page or short link you requested does not exist or may have been removed.
        </p>
        <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
          <Link
            to="/"
            className="rounded-lg bg-zinc-950 px-4 py-2 text-sm font-medium text-white transition hover:bg-zinc-800 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950"
          >
            Back to home
          </Link>
          <Link
            to="/dashboard"
            className="rounded-lg border border-zinc-200 bg-white px-4 py-2 text-sm font-medium text-zinc-800 transition hover:bg-zinc-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950"
          >
            Open dashboard
          </Link>
        </div>
      </div>
    </section>
  );
}
