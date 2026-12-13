import { Navigate, Outlet } from 'react-router';
import { useAuth } from '../lib/auth';

export function ProtectedRoute() {
  const { user, isInitializing } = useAuth();

  if (isInitializing) {
    return (
      <div
        role="status"
        aria-busy="true"
        className="mx-auto flex max-w-md flex-col items-center justify-center gap-3 rounded-2xl border border-zinc-200 bg-white p-10 text-center shadow-xs"
      >
        <span
          className="h-5 w-5 animate-spin rounded-full border-2 border-zinc-300 border-t-zinc-950"
          aria-hidden="true"
        />
        <span className="text-sm font-medium text-zinc-600">Checking session...</span>
      </div>
    );
  }

  if (!user) {
    return <Navigate to="/login" replace />;
  }

  return <Outlet />;
}
