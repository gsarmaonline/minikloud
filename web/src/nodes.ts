import { notifications } from '@mantine/notifications'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, type NewNode, type Node, type NodeAuth } from './api'

const nodesKey = ['nodes'] as const

export function useNodes() {
  return useQuery({ queryKey: nodesKey, queryFn: api.nodes, refetchInterval: 15_000 })
}

export function useSSHKey() {
  return useQuery({ queryKey: ['ssh-key'], queryFn: api.sshKey, staleTime: Infinity })
}

function notifyResult(node: Node, action: string) {
  if (node.status === 'online') {
    notifications.show({ color: 'green', title: `${node.name} is online`, message: action })
  } else {
    notifications.show({
      color: 'red',
      title: `${node.name} is not reachable`,
      message: node.last_error ?? 'unknown error',
      autoClose: 8000,
    })
  }
}

function notifyError(err: Error) {
  notifications.show({ color: 'red', title: 'Request failed', message: err.message })
}

function useNodeMutation<T>(fn: (arg: T) => Promise<Node>, action: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: (node) => notifyResult(node, action),
    onError: notifyError,
    onSettled: () => qc.invalidateQueries({ queryKey: nodesKey }),
  })
}

export const useCreateNode = () =>
  useNodeMutation((n: NewNode) => api.createNode(n), 'Node added.')
export const useSetNodeAuth = () =>
  useNodeMutation(({ id, auth }: { id: number; auth: NodeAuth }) => api.setNodeAuth(id, auth), 'SSH login updated.')
export const useCheckNode = () => useNodeMutation((id: number) => api.checkNode(id), 'Check passed.')
export const useResetNodeHostKey = () =>
  useNodeMutation((id: number) => api.resetNodeHostKey(id), 'Host key reset and trusted.')

export function useDeleteNode() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.deleteNode,
    onError: notifyError,
    onSettled: () => qc.invalidateQueries({ queryKey: nodesKey }),
  })
}
