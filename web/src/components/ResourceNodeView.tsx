import { Group, Paper, Text, ThemeIcon } from '@mantine/core'
import { Handle, Position, type NodeProps } from '@xyflow/react'

import { kindStyle } from '../resources'
import type { ResourceNode } from '../store'

export function ResourceNodeView({ data, selected }: NodeProps<ResourceNode>) {
  const { icon: Icon, color } = kindStyle[data.type.kind]
  return (
    <Paper
      withBorder
      shadow={selected ? 'md' : 'xs'}
      p="xs"
      miw={180}
      style={{ borderColor: selected ? `var(--mantine-color-${color}-6)` : undefined }}
    >
      <Handle type="target" position={Position.Top} />
      <Group gap="sm" wrap="nowrap">
        <ThemeIcon color={color} variant="light" size="lg">
          <Icon size={20} />
        </ThemeIcon>
        <div>
          <Text size="sm" fw={600}>
            {data.name}
          </Text>
          <Text size="xs" c="dimmed">
            {data.type.label}
          </Text>
        </div>
      </Group>
      <Handle type="source" position={Position.Bottom} />
    </Paper>
  )
}
