import { Alert, Group, Loader, Paper, Stack, Text, ThemeIcon, Title } from '@mantine/core'
import { useQuery } from '@tanstack/react-query'

import { fetchResourceTypes, type ResourceType } from '../api'
import { DRAG_MIME, kindStyle } from '../resources'

function PaletteItem({ type }: { type: ResourceType }) {
  const { icon: Icon, color } = kindStyle[type.kind]
  return (
    <Paper
      withBorder
      p="xs"
      draggable
      style={{ cursor: 'grab' }}
      onDragStart={(e) => {
        e.dataTransfer.setData(DRAG_MIME, JSON.stringify(type))
        e.dataTransfer.effectAllowed = 'move'
      }}
    >
      <Group gap="sm" wrap="nowrap">
        <ThemeIcon color={color} variant="light">
          <Icon size={18} />
        </ThemeIcon>
        <div>
          <Text size="sm" fw={500}>
            {type.label}
          </Text>
          <Text size="xs" c="dimmed">
            {type.description}
          </Text>
        </div>
      </Group>
    </Paper>
  )
}

export function Palette() {
  const { data, isPending, error } = useQuery({
    queryKey: ['resource-types'],
    queryFn: fetchResourceTypes,
  })

  return (
    <Stack gap="xs">
      <Title order={6} c="dimmed" tt="uppercase">
        Resources
      </Title>
      {isPending && <Loader size="sm" />}
      {error && (
        <Alert color="red" title="API unreachable">
          {error.message}
        </Alert>
      )}
      {data?.map((t) => <PaletteItem key={t.kind} type={t} />)}
    </Stack>
  )
}
