import { useTranslation } from 'react-i18next';
import { AlertTriangle } from 'lucide-react';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import type { NodeInfo } from '@/types/node';

interface RemoveNodeDialogProps {
  node: NodeInfo | null;
  open: boolean;
  removing?: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: (node: NodeInfo) => void;
}

export function RemoveNodeDialog({
  node,
  open,
  removing = false,
  onOpenChange,
  onConfirm,
}: RemoveNodeDialogProps) {
  const { t } = useTranslation('nodes');
  if (!node) return null;
  const hasWorkload = node.bots.length > 0 || node.tasks.length > 0;

  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!removing) onOpenChange(next);
      }}
    >
      <AlertDialogContent data-testid="remove-node-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>{t('remove.title')}</AlertDialogTitle>
          <AlertDialogDescription>
            {t('remove.description', { name: node.name })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div
          className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 p-3 text-xs text-warning"
          data-testid="remove-node-impact"
        >
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          {hasWorkload ? (
            <div className="flex flex-col gap-1">
              <strong className="font-medium">{t('remove.impactTitle')}</strong>
              {node.bots.length > 0 && (
                <span>{t('remove.impactBots', { count: node.bots.length })}</span>
              )}
              {node.tasks.length > 0 && (
                <span>{t('remove.impactTasks', { count: node.tasks.length })}</span>
              )}
              <span>{t('remove.impactNoAutoMigrate')}</span>
              <span>{t('remove.localFilesKept')}</span>
            </div>
          ) : (
            <span>{t('remove.impactEmpty')}</span>
          )}
        </div>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={removing}>
            {t('remove.cancel')}
          </AlertDialogCancel>
          <AlertDialogAction
            className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            disabled={removing}
            data-testid="remove-node-confirm"
            onClick={(e) => {
              e.preventDefault();
              onConfirm(node);
            }}
          >
            {removing ? t('remove.removing') : t('remove.confirm')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
