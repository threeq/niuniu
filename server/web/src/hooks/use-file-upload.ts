import { useCallback, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { api } from '@/lib/api';
import { useAttachmentStore } from '@/stores/attachment-store';
import { toast } from 'sonner';

const MAX_FILE_SIZE = 10 * 1024 * 1024; // 10MB

export function useFileUpload(workspaceId: string) {
  const { t } = useTranslation('common');
  const store = useAttachmentStore();
  const fileInputRef = useRef<HTMLInputElement>(null);

  const uploadFile = useCallback(async (file: File) => {
    if (file.size > MAX_FILE_SIZE) {
      toast.error(t('errors.fileUploadTooLarge', { name: file.name, limit: '10MB' }));
      return;
    }
    store.addPendingAttachment(workspaceId, file.name, file.size);
    store.setUploading(true);
    try {
      const result = await api.uploadAttachment(workspaceId, file);
      store.movePendingToAttachment(workspaceId, file.name, {
        path: result.path,
        type: 'upload',
        name: result.name,
        mimeType: result.mimeType,
        size: result.size,
        originalSize: result.originalSize,
        optimized: result.optimized,
      });
    } catch {
      store.removePendingAttachment(workspaceId, file.name);
      toast.error(t('errors.fileUploadFailed', { name: file.name }));
    } finally {
      store.setUploading(false);
    }
  }, [workspaceId, store, t]);

  const uploadFiles = useCallback(async (files: FileList | File[]) => {
    await Promise.allSettled(Array.from(files).map((f) => uploadFile(f)));
  }, [uploadFile]);

  const openFilePicker = useCallback(() => {
    fileInputRef.current?.click();
  }, []);

  const handleFileInputChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    if (e.target.files) {
      uploadFiles(e.target.files);
      e.target.value = '';
    }
  }, [uploadFiles]);

  const handlePaste = useCallback((e: ClipboardEvent) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    // Collect EVERY file item before uploading: a single paste can carry many
    // files (e.g. several images copied from Finder/Explorer/Outlook). Uploading
    // inside the loop and returning on the first hit silently dropped the rest.
    const stamp = Date.now();
    const files: File[] = [];
    for (const item of Array.from(items)) {
      if (item.kind !== 'file') continue;
      const file = item.getAsFile();
      if (!file) continue;
      if (item.type.startsWith('image/')) {
        // Normalize non-standard MIME subtypes used by some Linux/macOS tools
        // e.g. image/x-png → png, image/x-bmp → bmp
        let ext = item.type.split('/')[1] || 'png';
        if (ext.startsWith('x-')) ext = ext.slice(2);
        // The index keeps names unique when several images share a timestamp;
        // the attachment store keys pending uploads by name.
        files.push(new File([file], `paste-${stamp}-${files.length}.${ext}`, { type: item.type }));
      } else {
        // Non-image files (documents, code, PDFs, etc.) — upload as-is.
        files.push(file);
      }
    }
    if (files.length === 0) return;
    e.preventDefault();
    void uploadFiles(files);
  }, [uploadFiles]);

  return { fileInputRef, uploadFiles, openFilePicker, handleFileInputChange, handlePaste };
}
