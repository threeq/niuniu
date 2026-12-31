import { describe, expect, it } from 'vitest';
import { migrateOpenPanels } from './workspace-panel-store';

describe('migrateOpenPanels', () => {
  it('maps legacy artifact and video panels onto files without duplicates', () => {
    expect(migrateOpenPanels(['chat', 'artifact'])).toEqual(['chat', 'files']);
    expect(migrateOpenPanels(['video'])).toEqual(['files']);
    expect(migrateOpenPanels(['artifact', 'video'])).toEqual(['files']);
    expect(migrateOpenPanels(['chat', 'files', 'artifact'])).toEqual(['chat', 'files']);
  });

  it('drops unknown panel ids and falls back to chat when nothing valid remains', () => {
    expect(migrateOpenPanels(['bogus', 42, null])).toEqual(['chat']);
    expect(migrateOpenPanels('not-an-array')).toEqual(['chat']);
    expect(migrateOpenPanels(['chat', 'bogus'])).toEqual(['chat']);
  });

  it('keeps valid panels unchanged', () => {
    expect(migrateOpenPanels(['chat', 'files', 'changes', 'terminal'])).toEqual([
      'chat',
      'files',
      'changes',
      'terminal',
    ]);
  });
});
