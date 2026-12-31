import { describe, expect, it, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ChatInput } from './chat-input';
import { api } from '@/lib/api';
import i18n from '@/i18n';
import { useChatPreferenceStore } from '@/stores/chat-preference-store';
import type { Session } from '@/types/api';

function withQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const baseWorkspace = {
  id: 1,
  name: 'w',
  path: '/',
  agent_status: 'idle',
} as unknown as Session;

describe('ChatInput IME composition guard', () => {
  afterEach(() => vi.restoreAllMocks());

  it('does not send on Ctrl+Enter while IME composition is active', () => {
    const onSend = vi.fn();
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={onSend} sessionState="idle" />
    ));
    const ta = screen.getByRole('textbox');
    fireEvent.change(ta, { target: { value: '你好' } });
    fireEvent.keyDown(ta, { key: 'Enter', ctrlKey: true, isComposing: true });
    expect(onSend).not.toHaveBeenCalled();
  });

  it('sends on Ctrl+Enter when not composing', () => {
    const onSend = vi.fn();
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={onSend} sessionState="idle" />
    ));
    const ta = screen.getByRole('textbox');
    fireEvent.change(ta, { target: { value: 'hello' } });
    fireEvent.keyDown(ta, { key: 'Enter', ctrlKey: true });
    expect(onSend).toHaveBeenCalledWith('hello', expect.any(Array));
  });
});

describe('ChatInput send-shortcut preference', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    useChatPreferenceStore.setState({ sendShortcut: 'ctrl_enter' });
  });

  it('does not send on plain Enter by default', () => {
    const onSend = vi.fn();
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={onSend} sessionState="idle" />
    ));
    const ta = screen.getByRole('textbox');
    fireEvent.change(ta, { target: { value: 'hello' } });
    fireEvent.keyDown(ta, { key: 'Enter' });
    expect(onSend).not.toHaveBeenCalled();
  });

  it('sends on plain Enter when the preference is Enter; Shift+Enter keeps a newline', () => {
    useChatPreferenceStore.setState({ sendShortcut: 'enter' });
    const onSend = vi.fn();
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={onSend} sessionState="idle" />
    ));
    const ta = screen.getByRole('textbox');
    fireEvent.change(ta, { target: { value: 'hello' } });

    fireEvent.keyDown(ta, { key: 'Enter', shiftKey: true });
    expect(onSend).not.toHaveBeenCalled();

    fireEvent.keyDown(ta, { key: 'Enter' });
    expect(onSend).toHaveBeenCalledWith('hello', expect.any(Array));
  });

  it('reflects the preference in the composer placeholder', () => {
    useChatPreferenceStore.setState({ sendShortcut: 'enter' });
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={vi.fn()} sessionState="idle" />
    ));
    const shortcut = i18n.t('panels.chatInput.shortcutEnter', { ns: 'sessions' });
    expect(screen.getByRole('textbox')).toHaveAttribute(
      'placeholder',
      i18n.t('panels.chatInput.idle', { ns: 'sessions', shortcut }),
    );
  });
});

describe('ChatInput engine placeholder', () => {
  afterEach(() => vi.restoreAllMocks());

  it('uses the Niuniu Agent prompt (not Codex) for niuniu workspaces', () => {
    const workspace = { ...baseWorkspace, cli_type: 'niuniu' } as Session;
    render(withQuery(
      <ChatInput workspace={workspace} onSend={vi.fn()} sessionState="idle" />
    ));
    const shortcut = i18n.t('panels.chatInput.shortcutCtrlEnter', { ns: 'sessions' });
    const placeholder = screen.getByRole('textbox').getAttribute('placeholder');
    expect(placeholder).toBe(
      i18n.t('panels.chatInput.idleNiuniu', { ns: 'sessions', shortcut }),
    );
    expect(placeholder).toContain('Niuniu Agent');
    expect(placeholder).not.toContain('Codex');
  });

  it('keeps CLI-specific prompts for Codex and Qwen and generic fallback for others', () => {
    const shortcut = i18n.t('panels.chatInput.shortcutCtrlEnter', { ns: 'sessions' });
    const cases: Array<[string, string]> = [
      ['codex', 'panels.chatInput.idleCodex'],
      ['qwen', 'panels.chatInput.idleQwen'],
      ['cursor', 'panels.chatInput.idle'],
      ['dsh', 'panels.chatInput.idle'],
    ];
    for (const [cli_type, key] of cases) {
      const workspace = { ...baseWorkspace, cli_type } as Session;
      const { unmount } = render(withQuery(
        <ChatInput workspace={workspace} onSend={vi.fn()} sessionState="idle" />
      ));
      expect(screen.getByRole('textbox')).toHaveAttribute(
        'placeholder',
        i18n.t(key, { ns: 'sessions', shortcut }),
      );
      unmount();
    }
  });
});

describe('ChatInput composer controls', () => {
  it('keeps attachment, quick actions, permission mode and send always visible', () => {
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={vi.fn()} sessionState="idle" />
    ));
    expect(screen.getByText(i18n.t('panels.chatInput.attachment', { ns: 'sessions' }))).toBeInTheDocument();
    expect(screen.getByText(i18n.t('panels.quickActions.trigger', { ns: 'sessions' }))).toBeInTheDocument();
    expect(screen.getByTitle(i18n.t('panels.permissions.title', { ns: 'sessions' }))).toBeInTheDocument();
    expect(screen.getByText(i18n.t('panels.chatInput.send', { ns: 'sessions' }))).toBeInTheDocument();
  });

  it('tucks session, scenes, Claude settings and permission allowlist into the settings menu', async () => {
    const user = userEvent.setup();
    const workspace = { ...baseWorkspace, cli_type: 'claude' } as Session;
    render(withQuery(
      <ChatInput workspace={workspace} onSend={vi.fn()} sessionState="idle" />
    ));

    expect(screen.queryByRole('button', { name: '会话设置' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: i18n.t('panels.chatInput.settingsMenu', { ns: 'sessions' }) }));

    expect(await screen.findByRole('menuitem', { name: i18n.t('panels.workspaceSettings.triggerTitle', { ns: 'sessions' }) })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: i18n.t('panels.workspaceScenes.trigger', { ns: 'sessions' }) })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: i18n.t('panels.claudeSettings.title', { ns: 'sessions' }) })).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: i18n.t('permission.allowlist.title', { ns: 'sessions' }) })).toBeInTheDocument();
  });
});

describe('ChatInput DSH agent settings', () => {
  it('shows the DSH settings entry in the settings menu for dsh workspaces', async () => {
    const user = userEvent.setup();
    const workspace = { ...baseWorkspace, cli_type: 'dsh' } as Session;
    render(withQuery(
      <ChatInput workspace={workspace} onSend={vi.fn()} sessionState="idle" />
    ));
    await user.click(screen.getByRole('button', { name: i18n.t('panels.chatInput.settingsMenu', { ns: 'sessions' }) }));
    expect(
      await screen.findByRole('menuitem', { name: i18n.t('panels.dshSettings.title', { ns: 'sessions' }) }),
    ).toBeInTheDocument();
  });

  it('hides the DSH settings entry for other engines', async () => {
    const user = userEvent.setup();
    const workspace = { ...baseWorkspace, cli_type: 'claude' } as Session;
    render(withQuery(
      <ChatInput workspace={workspace} onSend={vi.fn()} sessionState="idle" />
    ));
    await user.click(screen.getByRole('button', { name: i18n.t('panels.chatInput.settingsMenu', { ns: 'sessions' }) }));
    expect(
      screen.queryByRole('menuitem', { name: i18n.t('panels.dshSettings.title', { ns: 'sessions' }) }),
    ).not.toBeInTheDocument();
  });
});

// The drop path is plain HTML5 drag and drop — the same code runs in the
// browser and inside the desktop webview. The desktop shell used to swallow the
// events natively (Tauri's drag-drop handler); these tests pin the web side, so
// a regression there can no longer hide behind "it's probably the shell".
describe('ChatInput file drop', () => {
  afterEach(() => vi.restoreAllMocks());

  it('uploads files dropped onto the input area', async () => {
    const upload = vi.spyOn(api, 'uploadAttachment').mockResolvedValue({
      path: '/tmp/dropped.png',
      name: 'dropped.png',
      mimeType: 'image/png',
      size: 3,
      originalSize: 3,
      optimized: false,
    } as Awaited<ReturnType<typeof api.uploadAttachment>>);
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={vi.fn()} sessionState="idle" />
    ));

    const file = new File(['abc'], 'dropped.png', { type: 'image/png' });
    // Fired on the textarea: the drop zone is its wrapper, and the event
    // bubbles to it exactly as a real drop on the input would.
    fireEvent.drop(screen.getByRole('textbox'), { dataTransfer: { files: [file] } });

    await waitFor(() => expect(upload).toHaveBeenCalledWith('1', file));
  });

  it('uploads every file in a single paste, not just the first', async () => {
    const upload = vi.spyOn(api, 'uploadAttachment').mockImplementation(async (_ws, file) => ({
      path: `/tmp/${file.name}`,
      name: file.name,
      mimeType: file.type,
      size: file.size,
      originalSize: file.size,
      optimized: false,
    } as Awaited<ReturnType<typeof api.uploadAttachment>>));
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={vi.fn()} sessionState="idle" />
    ));

    const first = new File(['a'], 'image.png', { type: 'image/png' });
    const second = new File(['b'], 'image.png', { type: 'image/png' });
    const items = [first, second].map((file) => ({
      kind: 'file',
      type: file.type,
      getAsFile: () => file,
    }));
    fireEvent.paste(screen.getByRole('textbox'), {
      clipboardData: { items } as unknown as DataTransfer,
    });

    await waitFor(() => expect(upload).toHaveBeenCalledTimes(2));
    const names = upload.mock.calls.map((call) => (call[1] as File).name);
    expect(names.every((name) => name.startsWith('paste-'))).toBe(true);
    // Pending uploads are keyed by filename, so multi-image pastes must not
    // collapse onto the same name.
    expect(new Set(names).size).toBe(2);
  });

  it('shows the drop hint while a file is dragged over the input', () => {
    render(withQuery(
      <ChatInput workspace={baseWorkspace} onSend={vi.fn()} sessionState="idle" />
    ));

    fireEvent.dragOver(screen.getByRole('textbox'), {
      dataTransfer: { files: [new File(['abc'], 'dropped.png')] },
    });

    expect(screen.getByText(i18n.t('panels.chatInput.dropZone', { ns: 'sessions' }))).toBeInTheDocument();
  });
});
