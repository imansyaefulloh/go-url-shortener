import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { describe, expect, it } from 'vitest';
import { AuthProvider } from '../lib/auth';
import { AppRoutes } from '../routes/AppRouter';

describe('NotFoundPage', () => {
  it('renders 404 Page not found view for unknown SPA routes', () => {
    render(
      <AuthProvider>
        <MemoryRouter initialEntries={['/does-not-exist']}>
          <AppRoutes />
        </MemoryRouter>
      </AuthProvider>,
    );

    expect(screen.getByRole('heading', { name: /page not found/i })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /back to home/i })).toHaveAttribute('href', '/');
  });
});
