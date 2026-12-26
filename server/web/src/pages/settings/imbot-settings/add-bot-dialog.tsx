import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMutation } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { toast } from 'sonner';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Button } from '@/components/ui/button';
import { imbotOwnerApi } from '@/lib/imbot-api';
import type { ImBotChannelType, ImBotConnectionMode } from '@/types/imbot';

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

const PLATFORMS: { value: ImBotChannelType; labelKey: string }[] = [
  { value: 'lark', labelKey: 'imbot.typeLark' },
  { value: 'telegram', labelKey: 'imbot.typeTelegram' },
  { value: 'dingtalk', labelKey: 'imbot.typeDingtalk' },
  { value: 'wework', labelKey: 'imbot.typeWework' },
  { value: 'wechat', labelKey: 'imbot.typeWechat' },
];

// Owner-level "new connection" entry (Bot-first IM model). Channel connections
// belong to the Owner (no project); credentials are never typed into this
// dialog — we mint a one-time Owner-scoped onboarding link and send the user to
// the secure credential/QR-scan page. Chat bindings are configured per Bot.
export function AddBotDialog({ open, onOpenChange }: Props) {
  const { t } = useTranslation('settings');
  const navigate = useNavigate();
  const [platform, setPlatform] = useState<ImBotChannelType>('lark');
  const [name, setName] = useState('');
  const [connectionMode, setConnectionMode] = useState<ImBotConnectionMode>('stream');

  const onboarding = useMutation({
    mutationFn: () =>
      imbotOwnerApi.createOnboardingToken({
        platform,
        channel_name: name.trim(),
        connection_mode: platform === 'wechat' ? 'stream' : connectionMode,
      }),
    onSuccess: (data) => {
      onOpenChange(false);
      setName('');
      const token = data.token || data.url.split('/').pop() || '';
      if (!token) {
        toast.error('onboarding token missing');
        return;
      }
      void navigate({ to: '/imbot/onboarding/$token', params: { token } });
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : String(e)),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('imbot.addBot')}</DialogTitle>
          <DialogDescription>{t('imbot.addBotDesc')}</DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="grid gap-1.5">
            <Label className="text-sm">{t('imbot.onboardingPlatform')}</Label>
            <Select value={platform} onValueChange={(v) => setPlatform(v as ImBotChannelType)}>
              <SelectTrigger aria-label={t('imbot.onboardingPlatform')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PLATFORMS.map((p) => (
                  <SelectItem key={p.value} value={p.value}>
                    {t(p.labelKey)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="grid gap-1.5">
            <Label className="text-sm" htmlFor="imbot-onboarding-name">
              {t('imbot.onboardingChannelName')}
            </Label>
            <Input
              id="imbot-onboarding-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t('imbot.onboardingChannelNamePlaceholder')}
            />
          </div>

          {platform !== 'wechat' && (
            <div className="grid gap-1.5">
              <Label className="text-sm">{t('imbot.onboardingMode')}</Label>
              <Select
                value={connectionMode}
                onValueChange={(v) => setConnectionMode(v as ImBotConnectionMode)}
              >
                <SelectTrigger aria-label={t('imbot.onboardingMode')}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="stream">{t('imbot.modeStream')}</SelectItem>
                  <SelectItem value="webhook">{t('imbot.modeWebhook')}</SelectItem>
                </SelectContent>
              </Select>
            </div>
          )}

          <p className="text-xs text-warm-text-muted">{t('imbot.addBotChannelHint')}</p>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={onboarding.isPending}
          >
            {t('imbot.cancel')}
          </Button>
          <Button
            type="button"
            disabled={name.trim().length === 0 || onboarding.isPending}
            onClick={() => onboarding.mutate()}
          >
            {onboarding.isPending ? t('imbot.starting') : t('imbot.startOnboarding')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
