import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api } from './api'

const fail = (err: Error) => notifications.show({ color: 'red', title: 'Request failed', message: err.message })

export const useGitSync = () =>
  useQuery({ queryKey: ['git-sync'], queryFn: api.gitSync, refetchInterval: 15_000 })

export function useSetGitSync() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.setGitSync,
    onError: fail,
    onSuccess: (data) => qc.setQueryData(['git-sync'], data),
  })
}

/** A run changes what the page shows and which apps are managed, so refresh both. */
function useRun(fn: () => Promise<unknown>) {
  const qc = useQueryClient()
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ['git-sync'] })
    qc.invalidateQueries({ queryKey: ['apps'] })
  }
  return useMutation({ mutationFn: fn, onError: (e: Error) => { fail(e); refresh() }, onSuccess: refresh })
}

export const useGitSyncExport = () => useRun(api.gitSyncExport)
export const useGitSyncApply = () => useRun(api.gitSyncApply)

/** The plan is shown, not kept: it changes nothing. */
export const useGitSyncPlan = () => useMutation({ mutationFn: api.gitSyncPlan, onError: fail })

export function useRotateGitSyncHook() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.rotateGitSyncHook,
    onError: fail,
    onSuccess: (data) => qc.setQueryData(['git-sync'], data),
  })
}
