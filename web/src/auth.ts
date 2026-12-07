import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api } from './api'

const meKey = ['auth', 'me'] as const

export function useCurrentUser() {
  return useQuery({ queryKey: meKey, queryFn: api.me, staleTime: 60_000, retry: false })
}

export function useLogin() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ username, password }: { username: string; password: string }) =>
      api.login(username, password),
    onSuccess: (user) => qc.setQueryData(meKey, user),
  })
}

export function useLogout() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.logout,
    onSettled: () => {
      // Drop every cached query so no data from this session survives.
      qc.clear()
      qc.setQueryData(meKey, null)
    },
  })
}
