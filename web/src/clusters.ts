import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, type ClusterDetail, type OffsiteInput } from './api'

const busy = (d?: ClusterDetail) =>
  d?.nodes.some((n) => n.k3s.status === 'installing' || n.k3s.status === 'uninstalling') ?? false

export function useClusters() {
  return useQuery({ queryKey: ['clusters'], queryFn: api.clusters, refetchInterval: 15_000 })
}

export function useCluster(id: number) {
  return useQuery({
    queryKey: ['clusters', id],
    queryFn: () => api.cluster(id),
    // Poll quickly while a node is being installed or uninstalled.
    refetchInterval: (q) => (busy(q.state.data) ? 3_000 : 15_000),
  })
}

export function useJob(id: number | null) {
  return useQuery({
    queryKey: ['jobs', id],
    queryFn: () => api.job(id!),
    enabled: id !== null,
    refetchInterval: (q) => (q.state.data?.status === 'running' ? 1_000 : false),
  })
}

function notifyError(err: Error) {
  notifications.show({ color: 'red', title: 'Request failed', message: err.message })
}

/** Mutation that refreshes nodes and clusters when it settles. */
function useInvalidating<A, R>(fn: (a: A) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onError: notifyError,
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['clusters'] })
      qc.invalidateQueries({ queryKey: ['nodes'] })
    },
  })
}

export const useCreateCluster = () =>
  useInvalidating((input: Parameters<typeof api.createCluster>[0]) => api.createCluster(input))
export const useCloudAccounts = () => useQuery({ queryKey: ['cloud', 'accounts'], queryFn: api.cloudAccounts })
export const useCloudOptions = (accountId: number | null) =>
  useQuery({
    queryKey: ['cloud', 'options', accountId],
    queryFn: () => api.cloudOptions(accountId!),
    enabled: accountId !== null,
    staleTime: 5 * 60_000,
  })
export function useCreateCloudAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.createCloudAccount,
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['cloud', 'accounts'] }),
  })
}
export function useSetCloudAccountReadOnly() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, readOnly, confirm }: { id: number; readOnly: boolean; confirm?: string }) =>
      api.setCloudAccountReadOnly(id, readOnly, confirm),
    onError: notifyError,
    onSettled: () => qc.invalidateQueries({ queryKey: ['cloud', 'accounts'] }),
  })
}
export function useDeleteCloudAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteCloudAccount,
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['cloud', 'accounts'] }),
  })
}
export const useProvision = (clusterId: number) =>
  useInvalidating((input: Parameters<typeof api.provision>[1]) => api.provision(clusterId, input))
export const useApiTokens = () => useQuery({ queryKey: ['tokens'], queryFn: api.apiTokens })
export function useCreateApiToken() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.createApiToken,
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tokens'] }),
  })
}
export function useDeleteApiToken() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteApiToken,
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tokens'] }),
  })
}
export const useTailscale = () => useQuery({ queryKey: ['tailscale'], queryFn: api.tailscale })
export function useSetTailscaleKey() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (key: string | null) => {
      if (key === null) await api.deleteTailscaleKey()
      else await api.setTailscaleKey(key)
    },
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tailscale'] }),
  })
}
export const useCloudStatus = (clusterId: number) =>
  useQuery({
    queryKey: ['clusters', clusterId, 'cloud'],
    queryFn: () => api.cloudStatus(clusterId),
    // Look often while servers are being made, and now and then otherwise.
    refetchInterval: (q) => (q.state.data?.working ? 3_000 : 15_000),
  })

/** Mutation that refreshes the cluster and its cloud status when it settles. */
function useCloudAction<A, R>(fn: (a: A) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onError: notifyError,
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['clusters'] })
      qc.invalidateQueries({ queryKey: ['nodes'] })
    },
  })
}
export const useReconcileCloud = () => useCloudAction((clusterId: number) => api.reconcileCloud(clusterId))
export const useAdoptCluster = () => useCloudAction((clusterId: number) => api.adoptCluster(clusterId))
export const useReplaceServer = () => useCloudAction((nodeId: number) => api.replaceServer(nodeId))
export const useUnlockState = () => useCloudAction((name: string) => api.unlockState(name))
export const useNewStateToken = () => useMutation({ mutationFn: (name: string) => api.newStateToken(name), onError: notifyError })
export const useDestroyServer = () => useInvalidating((nodeId: number) => api.destroyServer(nodeId))

export function useDeleteCluster() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteCluster,
    onError: notifyError,
    onSuccess: (_, id) => {
      // Drop the deleted cluster's query so it is not refetched (404).
      qc.removeQueries({ queryKey: ['clusters', id], exact: true })
      qc.invalidateQueries({ queryKey: ['clusters'], exact: true })
      qc.invalidateQueries({ queryKey: ['nodes'] })
    },
  })
}
export const useSetNodeCluster = () =>
  useInvalidating(({ nodeId, clusterId }: { nodeId: number; clusterId: number | null }) =>
    api.setNodeCluster(nodeId, clusterId),
  )
export const useInstallK3s = () => useInvalidating((nodeId: number) => api.installK3s(nodeId))
export const useUninstallK3s = () => useInvalidating((nodeId: number) => api.uninstallK3s(nodeId))

export function usePlatform(clusterId: number) {
  return useQuery({
    queryKey: ['clusters', clusterId, 'platform'],
    queryFn: () => api.platform(clusterId),
    // Poll quickly while an apply runs, so each component's state follows it.
    refetchInterval: (q) => (q.state.data?.last_job?.status === 'running' ? 3_000 : 15_000),
  })
}

function usePlatformMutation<A, R>(clusterId: number, fn: (a: A) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onError: notifyError,
    onSettled: () => qc.invalidateQueries({ queryKey: ['clusters', clusterId, 'platform'] }),
  })
}

export function useSetPlatformAddons(clusterId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (addons: string[]) => api.setPlatformAddons(clusterId, addons),
    onError: notifyError,
    // The response is the new state. Store it at once, so the next toggle
    // builds on it and not on the state from before this one.
    onSuccess: (p) => qc.setQueryData(['clusters', clusterId, 'platform'], p),
  })
}
export function useOffsite(clusterId: number) {
  return useQuery({ queryKey: ['clusters', clusterId, 'offsite'], queryFn: () => api.offsite(clusterId) })
}

export function useAlerts(clusterId: number) {
  return useQuery({ queryKey: ['clusters', clusterId, 'alerts'], queryFn: () => api.alerts(clusterId) })
}

export function useSetAlerts(clusterId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (url: string) => api.setAlerts(clusterId, url),
    onError: (err: Error) => notifications.show({ color: 'red', title: 'Request failed', message: err.message }),
    onSuccess: (a) => qc.setQueryData(['clusters', clusterId, 'alerts'], a),
  })
}

export function useTestAlerts(clusterId: number) {
  return useMutation({
    mutationFn: () => api.testAlerts(clusterId),
    onError: (err: Error) => notifications.show({ color: 'red', title: 'Request failed', message: err.message }),
  })
}

/** Tries a target from the cluster without saving it. */
export function useTestOffsite(clusterId: number) {
  return useMutation({
    mutationFn: (input: Partial<OffsiteInput>) => api.testOffsite(clusterId, input),
    onError: (err: Error) => notifications.show({ color: 'red', title: 'Request failed', message: err.message }),
  })
}

export function useSetOffsite(clusterId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: Partial<OffsiteInput>) => api.setOffsite(clusterId, input),
    onError: notifyError,
    onSuccess: (t) => qc.setQueryData(['clusters', clusterId, 'offsite'], t),
  })
}

export function useSetIssuer(clusterId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (issuer: string) => api.setIssuer(clusterId, issuer),
    onError: notifyError,
    onSuccess: (p) => qc.setQueryData(['clusters', clusterId, 'platform'], p),
  })
}

export function useSetTLS(clusterId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ email, staging }: { email: string; staging: boolean }) =>
      api.setTLS(clusterId, email, staging),
    onError: notifyError,
    onSuccess: (p) => qc.setQueryData(['clusters', clusterId, 'platform'], p),
  })
}
export const useApplyPlatform = (clusterId: number) =>
  usePlatformMutation(clusterId, () => api.applyPlatform(clusterId))

export const useCapabilities = () => useQuery({ queryKey: ['capabilities'], queryFn: api.capabilities, staleTime: 60_000 })
