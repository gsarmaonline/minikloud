import { Badge, Loader } from '@mantine/core'

import type { Node } from '../../api'

const colors = {
  none: 'gray',
  installing: 'blue',
  installed: 'green',
  failed: 'red',
  uninstalling: 'orange',
} as const

export function K3sBadge({ node }: { node: Node }) {
  const { role, status } = node.k3s
  if (status === 'none') {
    return (
      <Badge color="gray" variant="outline">
        no k3s
      </Badge>
    )
  }
  const working = status === 'installing' || status === 'uninstalling'
  return (
    <Badge
      color={colors[status]}
      variant="light"
      leftSection={working ? <Loader size={10} color={colors[status]} /> : undefined}
    >
      {role ? `${role} · ${status}` : status}
    </Badge>
  )
}
