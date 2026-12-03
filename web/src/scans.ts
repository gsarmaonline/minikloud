import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef } from 'react'

import { fetchScans, type ScanStatus } from './api'

export const scanStatusColor: Record<ScanStatus, string> = {
  running: 'blue',
  succeeded: 'green',
  partial: 'yellow',
  failed: 'red',
}

// useScans polls quickly while a scan runs and slowly otherwise. When a scan
// finishes, inventory queries are refreshed.
export function useScans() {
  const queryClient = useQueryClient()
  const query = useQuery({
    queryKey: ['scans'],
    queryFn: fetchScans,
    refetchInterval: (q) => (q.state.data?.runningId ? 2000 : 30000),
  })

  const runningId = query.data?.runningId ?? 0
  const prevRunning = useRef(runningId)
  useEffect(() => {
    if (prevRunning.current && !runningId) {
      for (const key of ['stats', 'resources', 'graph', 'resource', 'rds-access']) {
        void queryClient.invalidateQueries({ queryKey: [key] })
      }
    }
    prevRunning.current = runningId
  }, [runningId, queryClient])

  return query
}
