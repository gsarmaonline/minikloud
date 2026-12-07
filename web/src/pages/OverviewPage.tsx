import { Badge, Card, Group, SimpleGrid, Stack, Text, Title } from '@mantine/core'
import { IconApps, IconDatabase, IconServer, IconTopologyStar3 } from '@tabler/icons-react'
import { useQuery } from '@tanstack/react-query'

import { api } from '../api'
import { useCurrentUser } from '../auth'
import { useClusters } from '../clusters'
import { useNodes } from '../nodes'


function ApiStatus() {
  const { data, isPending, isError } = useQuery({
    queryKey: ['health'],
    queryFn: api.health,
    refetchInterval: 10_000,
  })
  if (isPending) return <Badge color="gray">checking</Badge>
  if (isError) return <Badge color="red">API down</Badge>
  return <Badge color="green">API {data.status}</Badge>
}

export function OverviewPage() {
  const { data: user } = useCurrentUser()
  const { data: nodes } = useNodes()
  const online = nodes?.filter((n) => n.status === 'online').length ?? 0
  const { data: clusters } = useClusters()
  const running = clusters?.filter((c) => c.servers > 0).length ?? 0

  const stats = [
    {
      label: 'Nodes',
      value: nodes?.length ?? '—',
      icon: IconServer,
      hint: nodes ? `${online} online` : undefined,
    },
    {
      label: 'Clusters',
      value: clusters?.length ?? '—',
      icon: IconTopologyStar3,
      hint: clusters ? `${running} running` : undefined,
    },
    { label: 'Apps', value: 0, icon: IconApps, hint: undefined },
    { label: 'Databases', value: 0, icon: IconDatabase, hint: undefined },
  ]

  return (
    <Stack>
      <Group justify="space-between">
        <div>
          <Title order={2}>Overview</Title>
          <Text c="dimmed">Welcome back, {user?.username}.</Text>
        </div>
        <ApiStatus />
      </Group>

      <SimpleGrid cols={{ base: 1, sm: 2, lg: 4 }}>
        {stats.map(({ label, value, icon: Icon, hint }) => (
          <Card key={label} withBorder padding="lg">
            <Group justify="space-between">
              <Text size="sm" c="dimmed" fw={500}>
                {label}
              </Text>
              <Icon size={20} stroke={1.5} />
            </Group>
            <Text fz={32} fw={700} mt="sm">
              {value}
            </Text>
            {hint && (
              <Text size="sm" c="dimmed">
                {hint}
              </Text>
            )}
          </Card>
        ))}
      </SimpleGrid>
    </Stack>
  )
}
