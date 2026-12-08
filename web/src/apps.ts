import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, type ImportRequest } from './api'

function notifyError(err: Error) {
  notifications.show({ color: 'red', title: 'Request failed', message: err.message })
}

export function useApps() {
  return useQuery({
    queryKey: ['apps'],
    queryFn: api.apps,
    refetchInterval: (q) => (q.state.data?.some((a) => a.status === 'deploying') ? 3_000 : 15_000),
  })
}

export function useApp(id: number) {
  return useQuery({
    queryKey: ['apps', id],
    queryFn: () => api.app(id),
    refetchInterval: (q) => (q.state.data?.status === 'deploying' ? 2_000 : false),
  })
}

/** Live workloads of an app. Each call goes to the cluster, so poll gently. */
export function useAppStatus(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ['apps', id, 'status'],
    queryFn: () => api.appStatus(id),
    enabled,
    refetchInterval: 10_000,
  })
}

/** Pods with CPU and memory use. Each call goes to the cluster. */
export function useAppPods(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ['apps', id, 'pods'],
    queryFn: () => api.appPods(id),
    enabled,
    refetchInterval: 10_000,
  })
}

export function useAppLogs(
  id: number,
  req: { pod: string; container: string; tail: number; previous: boolean } | null,
  follow: boolean,
) {
  return useQuery({
    queryKey: ['apps', id, 'logs', req],
    queryFn: () => api.appLogs(id, req!.pod, req!.container, req!.tail, req!.previous),
    enabled: req !== null,
    refetchInterval: follow ? 3_000 : false,
    // Keep the old lines on screen while the next read is on its way.
    placeholderData: (prev) => prev,
  })
}

export function useReleases(id: number, enabled: boolean) {
  return useQuery({
    queryKey: ['apps', id, 'releases'],
    queryFn: () => api.releases(id),
    enabled,
    refetchInterval: (q) => (q.state.data?.some((r) => r.status === 'running') ? 3_000 : 20_000),
  })
}

export function useRollback(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (release: number) => api.rollback(id, release),
    onError: notifyError,
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['apps', id] })
      qc.invalidateQueries({ queryKey: ['apps', id, 'releases'] })
    },
  })
}

export function useHook(id: number) {
  return useQuery({ queryKey: ['apps', id, 'hook'], queryFn: () => api.hook(id) })
}

export function useRotateHook(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.rotateHook(id),
    onError: notifyError,
    onSuccess: (hook) => qc.setQueryData(['apps', id, 'hook'], hook),
  })
}

export function useBackups(id: number, enabled: boolean) {
  return useQuery({ queryKey: ['apps', id, 'backups'], queryFn: () => api.backups(id), enabled })
}

/** Starts a backup or restore job; the list is refetched when the job ends. */
export function useBackupActions(id: number) {
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: ['apps', id, 'backups'] })
  return {
    backupNow: useMutation({
      mutationFn: (attachment: string) => api.backupNow(id, attachment),
      onError: notifyError,
      onSettled: refresh,
    }),
    restore: useMutation({
      mutationFn: ({ attachment, file }: { attachment: string; file: string }) =>
        api.restoreBackup(id, attachment, file),
      onError: notifyError,
      onSettled: refresh,
    }),
    refresh,
  }
}

export const useImportCompose = () =>
  useMutation({ mutationFn: (req: ImportRequest) => api.importCompose(req), onError: notifyError })

export function useCreateApp() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ clusterId, spec }: { clusterId: number; spec: string }) => api.createApp(clusterId, spec),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['apps'], exact: true }),
  })
}

export function useUpdateAppSpec(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (spec: string) => api.updateAppSpec(id, spec),
    onError: notifyError,
    onSuccess: (app) => {
      qc.setQueryData(['apps', id], app)
      qc.invalidateQueries({ queryKey: ['apps'], exact: true })
    },
  })
}

export function useDeployApp(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.deployApp(id),
    onError: notifyError,
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['clusters'] })
    },
  })
}

export function useDeleteApp() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteApp,
    onError: notifyError,
    onSuccess: (_, id) => {
      qc.removeQueries({ queryKey: ['apps', id] })
      qc.invalidateQueries({ queryKey: ['apps'], exact: true })
    },
  })
}

export function usePlatformHealth(clusterId: number, enabled: boolean) {
  return useQuery({
    queryKey: ['clusters', clusterId, 'platform', 'health'],
    queryFn: () => api.platformHealth(clusterId),
    enabled,
    refetchInterval: 15_000,
  })
}
