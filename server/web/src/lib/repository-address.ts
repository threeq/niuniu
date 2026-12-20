export type RepositoryAddressType = 'local' | 'remote';

/** Auto-detect whether the input is a local path or a remote Git URL. */
export function detectRepositoryAddressType(input: string): RepositoryAddressType {
  const trimmed = input.trim();
  if (!trimmed) return 'local';
  // URL schemes
  if (/^(https?|git|ssh|ftp|ftps|file):\/\//i.test(trimmed)) return 'remote';
  // SCP-style: git@host:path
  if (/^git@/.test(trimmed)) return 'remote';
  // Windows drive letter
  if (/^[a-zA-Z]:[\\/]/.test(trimmed)) return 'local';
  // Unix absolute path
  if (/^\//.test(trimmed)) return 'local';
  // Tilde
  if (/^~/.test(trimmed)) return 'local';
  return 'local';
}

/** Derive a display/repository name from a local path or remote URL. */
export function deriveRepositoryName(input: string, type: RepositoryAddressType): string {
  const trimmed = input.trim();
  if (!trimmed) return '';
  if (type === 'remote') {
    const match = trimmed.match(/(?:^|\/)([^/]+?)(?:\.git)?$/);
    return match ? match[1] : '';
  }
  const cleaned = trimmed.replace(/[\\/]+$/, '');
  const lastSep = Math.max(cleaned.lastIndexOf('/'), cleaned.lastIndexOf('\\'));
  return lastSep >= 0 ? cleaned.slice(lastSep + 1) : cleaned;
}
