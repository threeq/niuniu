import { useTranslation } from 'react-i18next';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { BotGroupsManager } from './bot-groups-manager';
import type { Bot } from '@/types/bot';

interface BotGroupsDialogProps {
  bot: Bot | null;
  onOpenChange: (open: boolean) => void;
}

export function BotGroupsDialog({ bot, onOpenChange }: BotGroupsDialogProps) {
  const { t } = useTranslation('bots');
  return (
    <Dialog open={!!bot} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {bot ? t('groups.botGroupsDialogTitle', { name: bot.name }) : ''}
          </DialogTitle>
          <DialogDescription>{t('groups.botGroupsDialogDesc')}</DialogDescription>
        </DialogHeader>
        {bot && <BotGroupsManager bot={bot} />}
      </DialogContent>
    </Dialog>
  );
}
