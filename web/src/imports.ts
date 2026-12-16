import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, type ImportKind } from './api'

const key = (kind: ImportKind) => ['imports', kind]

function notifyError(err: Error) {
  notifications.show({ color: 'red', message: err.message })
}

export function useImports(kind: ImportKind) {
  return useQuery({ queryKey: key(kind), queryFn: () => api.imports(kind) })
}

/** What an account has of a kind. Asked for afresh each time the picker opens. */
export function useDiscover(accountId: number | null, kind: ImportKind) {
  return useQuery({
    queryKey: ['discover', accountId, kind],
    queryFn: () => api.discoverImports(accountId!, kind),
    enabled: accountId !== null,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
}

export function useCreateImports(kind: ImportKind) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ accountId, ids }: { accountId: number; ids: string[] }) => api.createImports(accountId, kind, ids),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: key(kind) }),
  })
}

export function useRefreshImports(kind: ImportKind) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.refreshImports(kind),
    onError: notifyError,
    onSuccess: () => qc.invalidateQueries({ queryKey: key(kind) }),
  })
}

export function useForgetImport(kind: ImportKind) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.forgetImport(id),
    onError: notifyError,
    onSettled: () => qc.invalidateQueries({ queryKey: key(kind) }),
  })
}
