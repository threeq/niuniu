import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { I18nextProvider } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18n from '@/i18n';

const createOnboardingToken = vi.fn();
const navigate = vi.fn();

vi.mock('@/lib/imbot-api', () => ({
  imbotOwnerApi: {
    createOnboardingToken: (input: Record<string, unknown>) => createOnboardingToken(input),
  },
}));

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
}));

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock('@/components/ui/select', () => ({
  Select: ({
    value,
    onValueChange,
    children,
  }: {
    value?: string;
    onValueChange?: (value: string) => void;
    children?: React.ReactNode;
  }) => (
    <select value={value ?? ''} onChange={(e) => onValueChange?.(e.target.value)}>
      {children}
    </select>
  ),
  SelectTrigger: () => null,
  SelectValue: () => null,
  SelectContent: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  SelectItem: ({ value, children }: { value: string; children?: React.ReactNode }) => (
    <option value={value}>{children}</option>
  ),
}));

import { AddBotDialog } from './add-bot-dialog';

function renderDialog(open = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={qc}>
        <AddBotDialog open={open} onOpenChange={vi.fn()} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe('AddBotDialog (Owner-scoped onboarding)', () => {
  beforeEach(() => {
    createOnboardingToken.mockReset();
    navigate.mockReset();
  });

  it('mints an Owner-scoped onboarding token and navigates to the secure entry page', async () => {
    createOnboardingToken.mockResolvedValue({
      id: 1,
      token: 'tok-123',
      url: '/imbot/onboarding/tok-123',
      scope: 'owner',
      platform: 'lark',
      channel_name: '研发飞书',
      connection_mode: 'stream',
      expires_at: '',
    });
    renderDialog();
    const input = screen.getByLabelText(/渠道名称|Connection name/i);
    fireEvent.change(input, { target: { value: '研发飞书' } });
    fireEvent.click(screen.getByRole('button', { name: /开始接入|Start setup/i }));
    await waitFor(() => expect(createOnboardingToken).toHaveBeenCalledTimes(1));
    expect(createOnboardingToken).toHaveBeenCalledWith({
      platform: 'lark',
      channel_name: '研发飞书',
      connection_mode: 'stream',
    });
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: '/imbot/onboarding/$token',
        params: { token: 'tok-123' },
      }),
    );
  });

  it('disables submission until a channel name is provided', () => {
    renderDialog();
    const submit = screen.getByRole('button', { name: /开始接入|Start setup/i });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
  });
});
