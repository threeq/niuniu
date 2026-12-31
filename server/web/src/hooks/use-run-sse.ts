import { useEffect } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useAgentSSEStore } from '@/stores/agent-sse-store'
import type { AgentMessage } from '@/types/api'

/**
 * useRunSSE — subscribes to Phase 2 run SSE event topics and
 * invalidates TanStack Query cache accordingly.
 *
 * Topics handled:
 *   run_phase_started / run_phase_skipped / run_phase_aborted
 *   agent_lifecycle
 *
 * The workspace SSE channel is already open (WorkspacePage calls
 * agent-sse-store.addWorkspace). This hook registers a global handler
 * on top of that and does NOT open a second connection.
 *
 * @param workspaceId  Numeric workspace ID (as number).
 * @param projectId    Numeric project ID; pass 0 when unknown — issues query
 *                     invalidation will be skipped (no-op key never matches).
 */
interface Args {
  workspaceId: number
  projectId: number
}

export function useRunSSE({ workspaceId, projectId }: Args) {
  const qc = useQueryClient()

  useEffect(() => {
    const store = useAgentSSEStore.getState()

    const unsub = store.addGlobalHandler((msg: AgentMessage) => {
      switch (msg.type) {
        case 'run_phase_started':
        case 'run_phase_skipped':
        case 'run_phase_aborted':
          if (projectId > 0) {
            qc.invalidateQueries({ queryKey: ['issues', { projectId }] })
          }
          qc.invalidateQueries({ queryKey: ['session-active-run', workspaceId] })
          break

        case 'agent_lifecycle':
          qc.invalidateQueries({ queryKey: ['session-agents', workspaceId] })
          break

        default:
          break
      }
    })

    return () => {
      unsub()
    }
  }, [workspaceId, projectId, qc])
}
