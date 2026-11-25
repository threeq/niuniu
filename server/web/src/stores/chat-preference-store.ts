import { create } from 'zustand'
import { persist } from 'zustand/middleware'

// How the chat input sends a message:
//   ctrl_enter — plain Enter inserts a newline; Ctrl/Cmd+Enter sends (legacy default)
//   enter      — plain Enter sends; Shift+Enter inserts a newline
export type ChatSendShortcut = 'ctrl_enter' | 'enter'

interface ChatPreferenceState {
  sendShortcut: ChatSendShortcut
  setSendShortcut: (value: ChatSendShortcut) => void
}

export const CHAT_PREF_STORAGE_KEY = 'niuniu-chat-preferences'

export const useChatPreferenceStore = create<ChatPreferenceState>()(
  persist(
    (set) => ({
      sendShortcut: 'ctrl_enter',
      setSendShortcut: (sendShortcut) => set({ sendShortcut }),
    }),
    {
      name: CHAT_PREF_STORAGE_KEY,
      partialize: (state) => ({ sendShortcut: state.sendShortcut }),
    },
  ),
)
