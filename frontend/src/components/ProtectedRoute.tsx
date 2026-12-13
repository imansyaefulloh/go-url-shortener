import { Navigate, Outlet } from 'react-router';
import { useAuth } from '../lib/auth';

export function ProtectedRoute() {
  const { user, isInitializing } = useAuth();

  if (isInitializing) {
    return (
      <div role="status" className="py-12 text-center text-sm text-slate-600">
        Checking session...
      </div>
    );
  }

  if (!user) {
    return <Navigate to="/login" replace />;
  }

  return <Outlet />;
}
