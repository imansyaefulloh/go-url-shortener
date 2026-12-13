import { AuthProvider } from './lib/auth';

export default function App() {
  return (
    <AuthProvider>
      <main className="min-h-screen p-6">
        <h1 className="text-xl font-semibold">URL Shortener</h1>
      </main>
    </AuthProvider>
  );
}
