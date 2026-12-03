import { Badge, Group, Text, ThemeIcon } from '@mantine/core'

import { metaFor, stateColor } from '../inventoryTypes'

export function TypeLabel({ type }: { type: string }) {
  const { icon: Icon, color, label } = metaFor(type)
  return (
    <Group gap={6} wrap="nowrap">
      <ThemeIcon size="sm" variant="light" color={color}>
        <Icon size={14} />
      </ThemeIcon>
      <Text size="sm">{label}</Text>
    </Group>
  )
}

export function StateBadge({ state, deleted }: { state: string; deleted?: boolean }) {
  if (deleted) {
    return (
      <Badge color="gray" variant="outline">
        deleted
      </Badge>
    )
  }
  if (!state) return null
  return (
    <Badge color={stateColor(state)} variant="light">
      {state}
    </Badge>
  )
}
