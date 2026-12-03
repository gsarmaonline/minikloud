import { ActionIcon, Box, Group, Paper, Text, ThemeIcon, UnstyledButton } from '@mantine/core'
import { IconChevronDown, IconChevronRight, IconServer, IconWorld } from '@tabler/icons-react'
import { Handle, Position, type NodeProps } from '@xyflow/react'

import { useDetail } from '../detail'
import type { BoardNode } from '../flowLayout'
import { metaFor, stateColor } from '../inventoryTypes'
import { HoverName } from './HoverName'

export function BoardNodeView({ data }: NodeProps<BoardNode>) {
  const open = useDetail((s) => s.open)
  const meta = data.type ? metaFor(data.type) : null
  const Icon = data.kind === 'region' ? IconWorld : (meta?.icon ?? IconServer)
  const color = data.kind === 'region' ? 'blue' : (meta?.color ?? 'gray')
  const linked = data.kind === 'cluster' || data.kind === 'rds' || data.kind === 'instance'

  const label = (
    <Box style={{ minWidth: 0, flex: 1 }}>
      <HoverName text={data.title} fw={600} />
      {data.detail && (
        <Text size="xs" c="dimmed" truncate>
          {data.detail}
        </Text>
      )}
    </Box>
  )

  return (
    <Paper
      withBorder
      shadow="xs"
      px={6}
      w="100%"
      h="100%"
      style={{ display: 'flex', alignItems: 'center', overflow: 'hidden' }}
    >
      {linked && <Handle type="target" position={Position.Top} isConnectable={false} />}
      <Group gap={6} wrap="nowrap" style={{ minWidth: 0, flex: 1 }}>
        {data.expandable ? (
          <ActionIcon
            className="nodrag nopan"
            size="sm"
            variant="subtle"
            color="gray"
            aria-label={data.expanded ? 'Collapse' : 'Expand'}
            onClick={(event) => {
              event.stopPropagation()
              data.onToggle(data.toggleId)
            }}
          >
            {data.expanded ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />}
          </ActionIcon>
        ) : (
          <Box w={22} />
        )}
        <ThemeIcon color={color} variant="light" size="md">
          <Icon size={16} />
        </ThemeIcon>
        {data.arn ? (
          <UnstyledButton
            className="nodrag nopan"
            style={{ minWidth: 0, flex: 1, textAlign: 'left' }}
            onClick={() => open(data.arn!)}
          >
            {label}
          </UnstyledButton>
        ) : data.expandable ? (
          <UnstyledButton
            className="nodrag nopan"
            style={{ minWidth: 0, flex: 1, textAlign: 'left' }}
            onClick={() => data.onToggle(data.toggleId)}
          >
            {label}
          </UnstyledButton>
        ) : (
          label
        )}
        {data.state && (
          <Box
            title={data.state}
            w={8}
            h={8}
            style={{
              borderRadius: '50%',
              flexShrink: 0,
              background: `var(--mantine-color-${stateColor(data.state)}-6)`,
            }}
          />
        )}
      </Group>
      {linked && <Handle type="source" position={Position.Bottom} isConnectable={false} />}
    </Paper>
  )
}

