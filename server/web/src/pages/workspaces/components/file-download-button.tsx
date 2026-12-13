import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Download, Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { fetchFileWithProgress, saveBlobToLocal } from '@/lib/download-file';

/**
 * Download a raw file URL with progress and completion/error feedback.
 *
 * Shared by the content-viewer header, the diff toolbar, and the
 * unsupported-preview fallback so every download behaves identically. The
 * fallback used to be a bare `<a download>`, which gave the webview no
 * progress, completion, or failure signal.
 *
 * `getUrl` is invoked at click time on purpose: the raw endpoint caches for an
 * hour and some webviews ignore fetch's no-store for subresources, so a
 * render-time URL could still hand back the previous version of the file.
 */
export function FileDownloadButton({
  getUrl,
  name,
  variant = 'outline',
  size = 'sm',
  className,
}: {
  getUrl: () => string;
  name: string;
  variant?: React.ComponentProps<typeof Button>['variant'];
  size?: React.ComponentProps<typeof Button>['size'];
  className?: string;
}) {
  const { t } = useTranslation('workspaces');
  const [downloading, setDownloading] = useState(false);
  const [progress, setProgress] = useState(100);

  const handleDownload = async () => {
    if (downloading) return;
    setDownloading(true);
    setProgress(100);
    try {
      const base = getUrl();
      const url = `${base}${base.includes('?') ? '&' : '?'}_ts=${Date.now()}`;
      const blob = await fetchFileWithProgress(url, setProgress);
      saveBlobToLocal(blob, name);
      toast.success(t('filePreview.downloadDone', { name }));
    } catch {
      toast.error(t('filePreview.downloadFailed'));
    } finally {
      setDownloading(false);
    }
  };

  return (
    <Button
      variant={variant}
      size={size}
      className={cn('h-6 shrink-0 gap-1 px-2 text-xs', className)}
      onClick={handleDownload}
      disabled={downloading}
      title={t('filePreview.download')}
      aria-label={t('filePreview.download')}
    >
      {downloading ? (
        <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
      ) : (
        <Download className="h-3.5 w-3.5" aria-hidden="true" />
      )}
      <span className="hidden sm:inline">
        {downloading
          ? progress < 100
            ? `${progress}%`
            : t('filePreview.downloading')
          : t('filePreview.download')}
      </span>
    </Button>
  );
}
