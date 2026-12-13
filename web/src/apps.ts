import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, type ImportRequest, type MetricsRange } from './api'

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

export const useEnvironments = () => useQuery({ queryKey: ['environments'], queryFn: api.environments })

export function useCreateEnvironment() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ name, clusterId, isProtected }: { name: string; clusterId: number | null; isProtected: boolean }) =>
      api.createEnvironment(name, clusterId, isProtected),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['environments'] }),
  })
}

export function useSetEnvironmentProtected() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, isProtected }: { id: number; isProtected: boolean }) => api.setEnvironmentProtected(id, isProtected),
    onError: notifyError,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['environments'] })
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export const usePromotionPlan = (id: number, from: number | null) =>
  useQuery({
    queryKey: ['apps', id, 'promote', from],
    queryFn: () => api.promotionPlan(id, from!),
    enabled: from !== null,
    retry: false,
  })

export function usePromote(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ from, confirm }: { from: number; confirm?: string }) => api.promote(id, from, confirm),
    onError: notifyError,
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['apps', id, 'releases'] })
    },
  })
}

export function useDeleteEnvironment() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.deleteEnvironment(id),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['environments'] }),
  })
}

export function useAddToEnvironment(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ environment, clusterId }: { environment: string; clusterId?: number }) =>
      api.addToEnvironment(id, environment, clusterId),
    onError: notifyError,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['apps'] })
      qc.invalidateQueries({ queryKey: ['environments'] })
    },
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
    mutationFn: ({ release, confirm }: { release: number; confirm?: string }) => api.rollback(id, release, confirm),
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

export function useHookSigning(id: number) {
  const qc = useQueryClient()
  const set = (hook: Awaited<ReturnType<typeof api.hook>>) => qc.setQueryData(['apps', id, 'hook'], hook)
  return {
    rotateSecret: useMutation({ mutationFn: () => api.rotateHookSecret(id), onError: notifyError, onSuccess: set }),
    setRequired: useMutation({ mutationFn: (v: boolean) => api.setHookSigned(id, v), onError: notifyError, onSuccess: set }),
  }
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
    verify: useMutation({
      mutationFn: ({ attachment, offsite }: { attachment: string; offsite: boolean }) =>
        api.verifyBackup(id, attachment, offsite),
      onError: notifyError,
      onSettled: refresh,
    }),
    restore: useMutation({
      mutationFn: ({ attachment, file, confirm }: { attachment: string; file: string; confirm?: string }) =>
        api.restoreBackup(id, attachment, file, confirm),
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
    mutationFn: ({ clusterId, spec, environment }: { clusterId: number; spec: string; environment?: string }) =>
      api.createApp(clusterId, spec, environment),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['apps'], exact: true }),
  })
}

export function useUpdateAppSpec(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ spec, all, base }: { spec: string; all?: boolean; base?: string }) => api.updateAppSpec(id, spec, all, base),
    onError: notifyError,
    onSuccess: (app) => {
      qc.setQueryData(['apps', id], app)
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useScaleApp(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (v: { services: Record<string, { replicas: number; size: string }>; deploy: boolean; base?: string; confirm?: string }) =>
      api.scaleApp(id, v.services, v.deploy, v.base, v.confirm),
    onError: notifyError,
    onSuccess: ({ app }) => {
      qc.setQueryData(['apps', id], app)
      qc.invalidateQueries({ queryKey: ['apps'] })
    },
  })
}

export function useDeployApp(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ confirm, allowResourceChanges }: { confirm?: string; allowResourceChanges?: boolean } = {}) =>
      api.deployApp(id, confirm, allowResourceChanges),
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
    mutationFn: ({ id, confirm, destroyResources }: { id: number; confirm?: string; destroyResources?: string }) =>
      api.deleteApp(id, confirm, destroyResources),
    onError: notifyError,
    onSuccess: (_, { id }) => {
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

/** The cloud resources of an app, or of every app. */
export const useResources = (appId?: number) =>
  useQuery({ queryKey: ['resources', appId ?? 'all'], queryFn: () => api.resources(appId), refetchInterval: 15_000 })

export const useMetricsHome = () => useQuery({ queryKey: ['metrics-home'], queryFn: api.metricsHome })

export function useSetMetricsHome() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.setMetricsHome,
    onError: notifyError,
    onSuccess: (data) => {
      qc.setQueryData(['metrics-home'], data)
      qc.invalidateQueries({ queryKey: ['metrics'] })
    },
  })
}

/** What was measured for a node, cluster, app or data service. */
export const useMetrics = (subject: string, range: MetricsRange) =>
  useQuery({ queryKey: ['metrics', subject, range], queryFn: () => api.metrics(subject, range), refetchInterval: 60_000 })

/** What a database, cache or bucket of an app holds. */
export const useBrowse = (appId: number, name: string, params: Record<string, string | number>) =>
  useQuery({ queryKey: ['browse', appId, name, params], queryFn: () => api.browse(appId, name, params), retry: false })

/** Runs a statement in an app's Postgres. */
export const useRunQuery = (appId: number, name: string) =>
  useMutation({ mutationFn: (v: { sql: string; write: boolean }) => api.query(appId, name, v.sql, v.write) })

/** The databases and caches that run inside the clusters. */
export const useAttachments = () =>
  useQuery({ queryKey: ['attachments'], queryFn: api.attachments, refetchInterval: 15_000 })

export function useCheckResources(appId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.checkResources(appId),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['resources'] }),
  })
}

export function useDestroyResource() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ app, name }: { app: string; name: string }) => api.destroyResource(app, name),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['resources'] }),
  })
}

/** One platform component of a cluster: its workloads and pods, read from the cluster. */
export const useComponent = (clusterId: number, name: string) =>
  useQuery({
    queryKey: ['clusters', clusterId, 'platform', 'components', name],
    queryFn: () => api.component(clusterId, name),
    refetchInterval: 10_000,
    retry: false,
  })

export function useComponentLogs(
  clusterId: number,
  name: string,
  req: { pod: string; container: string; tail: number; previous: boolean } | null,
  follow: boolean,
) {
  return useQuery({
    queryKey: ['clusters', clusterId, 'platform', 'components', name, 'logs', req],
    queryFn: () => api.componentLogs(clusterId, name, req!.pod, req!.container, req!.tail, req!.previous),
    enabled: req !== null,
    refetchInterval: follow ? 3_000 : false,
    placeholderData: (prev) => prev,
  })
}
