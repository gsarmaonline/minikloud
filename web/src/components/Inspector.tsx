import { Stack, Text, TextInput, Title } from '@mantine/core'

import { useGraph } from '../store'

export function Inspector() {
  const node = useGraph((s) => s.nodes.find((n) => n.id === s.selectedId))
  const rename = useGraph((s) => s.rename)

  if (!node) {
    return (
      <Text size="sm" c="dimmed">
        Select a resource to edit its properties.
      </Text>
    )
  }

  return (
    <Stack gap="sm">
      <Title order={6} c="dimmed" tt="uppercase">
        {node.data.type.label}
      </Title>
      <TextInput
        label="Name"
        value={node.data.name}
        onChange={(e) => rename(node.id, e.currentTarget.value)}
      />
      <Text size="xs" c="dimmed">
        ID: {node.id}
      </Text>
    </Stack>
  )
}
