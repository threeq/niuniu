import { create } from 'zustand';
import type { Session } from '../api/types';

interface SessionDetailState {
  sessions: Record<string, Session>;
  setSession: (id: string, session: Session) => void;
  getSession: (id: string) => Session | undefined;
}

export const useSessionDetailStore = create<SessionDetailState>()((set, get) => ({
  sessions: {},
  setSession: (id, session) =>
    set((state) => ({
      sessions: { ...state.sessions, [id]: session },
    })),
  getSession: (id) => get().sessions[id],
}));
