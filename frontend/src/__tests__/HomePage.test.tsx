import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { apiClient, type ShortLink } from '../lib/api';
import { HomePage } from '../pages/HomePage';

function makeLink(overrides: Partial<ShortLink> = {}): ShortLink {
  return {
    id: 'link-1',
    code: 'abc1234',
    short_url: 'http://localhost:8088/abc1234',
    original_url: 'https://example.com/long',
    click_count: 0,
    expires_at: '2026-12-20T00:00:00Z',
    created_at: '2026-12-13T00:00:00Z',
    ...overrides,
  };
}

function renderHomePage() {
  return render(
    <MemoryRouter>
      <HomePage />
    </MemoryRouter>,
  );
}

describe('HomePage', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('renders quick-shorten form and anonymous 7-day expiration notice', () => {
    renderHomePage();

    expect(screen.getByPlaceholderText('https://example.com/very/long/url')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /shorten/i })).toBeInTheDocument();
    expect(screen.getByText(/7 days/i)).toBeInTheDocument();
  });

  it('shortens a URL, copies result to clipboard, resets input, and rotates idempotency key on 201', async () => {
    const user = userEvent.setup();
    const writeTextSpy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined);
    const firstLink = makeLink();
    const secondLink = makeLink({ id: 'link-2', code: 'xyz9876', short_url: 'http://localhost:8088/xyz9876' });

    const shortenSpy = vi
      .spyOn(apiClient, 'shorten')
      .mockResolvedValueOnce({ ok: true, status: 201, data: firstLink })
      .mockResolvedValueOnce({ ok: true, status: 201, data: secondLink });

    renderHomePage();

    const input = screen.getByPlaceholderText('https://example.com/very/long/url') as HTMLInputElement;
    await user.type(input, 'https://example.com/long');
    await user.click(screen.getByRole('button', { name: /shorten/i }));

    expect(await screen.findByText(firstLink.short_url)).toBeInTheDocument();
    expect(input.value).toBe('');
    expect(shortenSpy).toHaveBeenCalledTimes(1);
    const firstKey = shortenSpy.mock.calls[0][1];
    expect(firstKey).toBeTruthy();

    await user.click(screen.getByRole('button', { name: /copy/i }));
    expect(writeTextSpy).toHaveBeenCalledWith(firstLink.short_url);
    expect(await screen.findByRole('button', { name: /copied/i })).toBeInTheDocument();

    await user.type(input, 'https://example.com/another');
    await user.click(screen.getByRole('button', { name: /shorten/i }));

    await waitFor(() => expect(shortenSpy).toHaveBeenCalledTimes(2));
    const secondKey = shortenSpy.mock.calls[1][1];
    expect(secondKey).toBeTruthy();
    expect(secondKey).not.toBe(firstKey);
  });

  it('disables submit button while request is in flight', async () => {
    const user = userEvent.setup();
    let resolveRequest!: (value: Awaited<ReturnType<typeof apiClient.shorten>>) => void;
    const pending = new Promise<Awaited<ReturnType<typeof apiClient.shorten>>>((resolve) => {
      resolveRequest = resolve;
    });
    const shortenSpy = vi.spyOn(apiClient, 'shorten').mockReturnValueOnce(pending);

    renderHomePage();

    const input = screen.getByPlaceholderText('https://example.com/very/long/url');
    await user.type(input, 'https://example.com/slow');

    const submitBtn = screen.getByRole('button', { name: /shorten/i });
    await user.click(submitBtn);

    expect(submitBtn).toBeDisabled();
    expect(submitBtn).toHaveTextContent(/shortening/i);
    expect(shortenSpy).toHaveBeenCalledTimes(1);

    resolveRequest({ ok: true, status: 201, data: makeLink() });
    await waitFor(() => expect(submitBtn).not.toBeDisabled());
  });

  it('shows network error, reuses idempotency key on retry, and rotates key on input edit', async () => {
    const user = userEvent.setup();
    const shortenSpy = vi
      .spyOn(apiClient, 'shorten')
      .mockRejectedValueOnce(new Error('Network down'))
      .mockResolvedValueOnce({ ok: true, status: 201, data: makeLink() })
      .mockResolvedValueOnce({ ok: true, status: 201, data: makeLink({ code: 'edited1' }) });

    renderHomePage();

    const input = screen.getByPlaceholderText('https://example.com/very/long/url');
    await user.type(input, 'https://example.com/retry');
    await user.click(screen.getByRole('button', { name: /shorten/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/network error/i);
    const keyAfterFirstAttempt = shortenSpy.mock.calls[0][1];

    // Retry without editing input -> same idempotencyKey
    await user.click(screen.getByRole('button', { name: /shorten/i }));
    await waitFor(() => expect(shortenSpy).toHaveBeenCalledTimes(2));
    expect(shortenSpy.mock.calls[1][1]).toBe(keyAfterFirstAttempt);

    // Edit input -> new idempotencyKey
    await user.type(input, 'https://example.com/edited');
    await user.click(screen.getByRole('button', { name: /shorten/i }));
    await waitFor(() => expect(shortenSpy).toHaveBeenCalledTimes(3));
    expect(shortenSpy.mock.calls[2][1]).not.toBe(keyAfterFirstAttempt);
  });

  it('displays API error message when shorten fails', async () => {
    const user = userEvent.setup();
    vi.spyOn(apiClient, 'shorten').mockResolvedValueOnce({
      ok: false,
      status: 429,
      error: {
        code: 'RATE_LIMITED',
        message: 'Too many requests. Please slow down.',
        request_id: 'req-429',
      },
    });

    renderHomePage();

    await user.type(screen.getByPlaceholderText('https://example.com/very/long/url'), 'https://example.com/rl');
    await user.click(screen.getByRole('button', { name: /shorten/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent('Too many requests. Please slow down.');
  });
});
