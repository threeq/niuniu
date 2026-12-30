import { render, screen, within } from '@testing-library/react';
import { describe, it, expect, vi } from 'vitest';

vi.mock('@tanstack/react-router', () => ({
  Outlet: () => <div data-testid="route-outlet" />,
}));

vi.mock('@/hooks/use-notification-ws', () => ({ useNotificationWS: () => {} }));
vi.mock('@/hooks/use-focus-refetch', () => ({ useFocusRefetch: () => {} }));
vi.mock('@/hooks/use-reload-shortcut', () => ({ useReloadShortcut: () => {} }));
vi.mock('./global-rail', () => ({
  GlobalRail: () => <aside data-testid="app-rail" />,
}));
vi.mock('./license-banner', () => ({
  LicenseBanner: () => <div data-testid="license-banner" />,
}));
vi.mock('./consent-gate', () => ({ ConsentGate: () => null }));
vi.mock('./mfa-enroll-gate', () => ({ MfaEnrollGate: () => null }));

import { RootLayout } from './root-layout';

describe('<RootLayout />', () => {
  it('lays out the app rail beside the page content with no top header', () => {
    const { container } = render(<RootLayout />);

    const rail = screen.getByTestId('app-rail');
    const main = screen.getByRole('main');
    expect(container.querySelector('header')).toBeNull();
    expect(rail.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    const shell = rail.parentElement;
    expect(shell?.className).toContain('h-dvh');
    expect(shell?.className).toContain('flex');
    // License banner sits above the content column, to the right of the rail.
    const contentColumn = main.parentElement as HTMLElement;
    expect(within(contentColumn).getByTestId('license-banner')).toBeInTheDocument();
    expect(contentColumn.className).toContain('min-w-0');
    expect(contentColumn.className).toContain('flex-1');
    expect(main.className).toContain('flex-1');
    expect(screen.getByTestId('route-outlet')).toBeInTheDocument();
  });
});
