import { Suspense } from 'react';
import { Outlet } from '@tanstack/react-router';
import { Loader2 } from 'lucide-react';
import { GlobalRail } from './global-rail';
import { LicenseBanner } from './license-banner';
import { ConsentGate } from './consent-gate';
import { MfaEnrollGate } from './mfa-enroll-gate';
import { ProviderOnboardingDialog } from '@/components/onboarding/provider-onboarding';
import { useNotificationWS } from '@/hooks/use-notification-ws';
import { useFocusRefetch } from '@/hooks/use-focus-refetch';
import { useReloadShortcut } from '@/hooks/use-reload-shortcut';

// Fallback shown only inside the content area while a route-split page chunk is
// being fetched. The rail shell stays mounted, so navigation never blanks
// the whole app.
function RouteFallback() {
  return (
    <div className="flex h-full w-full items-center justify-center">
      <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
    </div>
  );
}

export function RootLayout() {
  useNotificationWS();
  useFocusRefetch();
  useReloadShortcut();

  return (
    <div className="flex h-dvh overflow-hidden">
      <GlobalRail />
      <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
        <LicenseBanner />
        <main className="flex-1 min-h-0 overflow-hidden">
          <Suspense fallback={<RouteFallback />}>
            <Outlet />
          </Suspense>
        </main>
      </div>
      {/* Both gates are fixed-position siblings at the same z-index, so the
          later one paints on top. ConsentGate is last deliberately: a member who
          owes both sees the agreement first, then the enrollment page. */}
      <MfaEnrollGate />
      <ProviderOnboardingDialog />
      <ConsentGate />
    </div>
  );
}
