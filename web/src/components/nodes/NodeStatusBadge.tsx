import { Badge, Tooltip } from '@mantine/core'

import type { Node } from '../../api'

const colors = { online: 'green', offline: 'red', pending: 'gray' } as const

export function NodeStatusBadge({ node }: { node: Node }) {
  const badge = (
    <Badge color={colors[node.status]} variant="light">
      {node.status}
    </Badge>
  )
  if (!node.last_error) return badge
  return (
    <Tooltip label={node.last_error} multiline w={320} withArrow>
      {badge}
    </Tooltip>
  )
}
