import { Box, Group, Paper, Text, ThemeIcon } from '@mantine/core'
import { Handle, Position, type Node, type NodeProps } from '@xyflow/react'

import type { InventoryResource } from '../api'
import { metaFor, stateColor } from '../inventoryTypes'

export type InventoryNode = Node<{ resource: InventoryResource }, 'inventory'>

export const NODE_WIDTH = 220
export const NODE_HEIGHT = 56

export function InventoryNodeView({ data, selected }: NodeProps<InventoryNode>) {
  const r = data.resource
  const { icon: Icon, color, label } = metaFor(r.type)
  return (
    <Paper
      withBorder
      shadow={selected ? 'md' : 'xs'}
      px="xs"
      w={NODE_WIDTH}
      h={NODE_HEIGHT}
      style={{
        display: 'flex',
        alignItems: 'center',
        borderColor: selected ? `var(--mantine-color-${color}-6)` : undefined,
      }}
    >
      <Handle type="target" position={Position.Top} isConnectable={false} />
      <Group gap="xs" wrap="nowrap" style={{ minWidth: 0, flex: 1 }}>
        <ThemeIcon color={color} variant="light" size="lg">
          <Icon size={20} />
        </ThemeIcon>
        <Box style={{ minWidth: 0, flex: 1 }}>
          <Text size="sm" fw={600} truncate>
            {r.name}
          </Text>
          <Text size="xs" c="dimmed" truncate>
            {label}
          </Text>
        </Box>
        {r.state && (
          <Box
            title={r.state}
            w={8}
            h={8}
            style={{ borderRadius: '50%', flexShrink: 0, background: `var(--mantine-color-${stateColor(r.state)}-6)` }}
          />
        )}
      </Group>
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </Paper>
  )
}
