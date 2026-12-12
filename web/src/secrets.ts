import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api } from './api'

const fail = (err: Error) => notifications.show({ color: 'red', title: 'Request failed', message: err.message })

export const useSecretStore = () => useQuery({ queryKey: ['secret-store'], queryFn: api.secretStore })
export const useOpenBao = (enabled: boolean) =>
  useQuery({ queryKey: ['openbao'], queryFn: api.openbao, enabled, refetchInterval: 10_000 })
export const useSecrets = () => useQuery({ queryKey: ['secrets'], queryFn: api.secrets })

export function useSetSecretStore() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.setSecretStore,
    onError: fail,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['secret-store'] })
      qc.invalidateQueries({ queryKey: ['secrets'] })
    },
  })
}

export function usePutSecret() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ name, value }: { name: string; value: string }) => api.putSecret(name, value),
    onError: fail,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['secrets'] }),
  })
}

export function useDeleteSecret() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteSecret,
    onError: fail,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['secrets'] }),
  })
}
