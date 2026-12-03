import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { availableCliTypes } from '@/lib/cli-availability'
import type { CliType } from '@/lib/cli-types'

/**
 * Engines installed on the agent host, derived from the shared system-deps
 * probe. While the probe loads/fails, all selectable engines are returned
 * (fail-open) — see availableCliTypes.
 */
export function useAvailableCliTypes(): readonly CliType[] {
  const { data } = useQuery({
    queryKey: ['system-deps'],
    queryFn: () => api.getSystemDeps(),
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })
  return useMemo(() => availableCliTypes(data?.tools), [data])
}
