import { Alert, Badge, Button, Card, Group, Loader, Stack, Table, Text, Title } from '@mantine/core'
import { IconExternalLink } from '@tabler/icons-react'
import { Link } from 'react-router'

import type { Cluster, ComponentHealth } from '../api'
import { usePlatformHealth } from '../apps'
import { useClusters, usePlatform } from '../clusters'

function healthBadge(h: ComponentHealth | undefined, installed: boolean) {
  if (!installed) return <Badge color="gray" variant="light">Not installed</Badge>
  if (!h) return <Badge color="gray" variant="light">Unknown</Badge>
  if (h.workloads.length === 0) return <Badge color="red" variant="light">Nothing running</Badge>
  const ready = h.workloads.filter((w) => w.ready >= w.desired).length
  return h.ready ? (
    <Badge color="green" variant="light">Healthy</Badge>
  ) : (
    <Badge color="red" variant="light">
      {ready}/{h.workloads.length} ready
    </Badge>
  )
}

function ClusterPlatform({ cluster }: { cluster: Cluster }) {
  if (!cluster.capabilities.platform) {
    return (
      <Card withBorder>
        <Group justify="space-between">
          <div>
            <Text fw={600} component={Link} to={`/clusters/${cluster.id}`} c="inherit">
              {cluster.name}
            </Text>
            <Text size="sm" c="dimmed">
              An existing cluster: its platform is managed by you.
            </Text>
          </div>
          <Button component={Link} to={`/clusters/${cluster.id}`} variant="default" size="xs">
            Settings
          </Button>
        </Group>
      </Card>
    )
  }
  return <ManagedPlatform cluster={cluster} />
}

function ManagedPlatform({ cluster }: { cluster: Cluster }) {
  const ready = cluster.servers > 0
  const platform = usePlatform(cluster.id)
  const health = usePlatformHealth(cluster.id, ready && (platform.data?.applied ?? '') !== '')
  const p = platform.data

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="md">
        <div>
          <Group gap="xs">
            <Text fw={600} component={Link} to={`/clusters/${cluster.id}`} c="inherit">
              {cluster.name}
            </Text>
            {p && (
              <Badge variant="light" color="gray">
                bundle {p.applied || 'none'}
              </Badge>
            )}
            {p && p.applied !== '' && p.applied !== p.bundle && (
              <Badge variant="light" color="yellow">
                {p.bundle} available
              </Badge>
            )}
            {health.isFetching && <Loader size={12} />}
          </Group>
          <Text size="sm" c="dimmed">
            {!ready
              ? 'Install k3s on a node first.'
              : p?.applied === ''
                ? 'The platform has not been applied yet.'
                : p && p.changes > 0
                  ? `${p.changes} ${p.changes === 1 ? 'change' : 'changes'} to apply`
                  : 'Up to date'}
          </Text>
        </div>
        <Button component={Link} to={`/clusters/${cluster.id}`} variant="default" size="xs">
          {p && p.applied !== '' ? 'Manage' : 'Set up'}
        </Button>
      </Group>

      {health.data?.error && (
        <Alert color="orange" mx="md" mb="md">
          Could not read the cluster: {health.data.error}
        </Alert>
      )}
      {p && p.applied !== '' && (
        <Table.ScrollContainer minWidth={560}>
          <Table verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Component</Table.Th>
                <Table.Th>Version</Table.Th>
                <Table.Th>Running</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {p.components
                .filter((c) => c.installed !== '')
                .map((c) => {
                  const h = health.data?.components.find((x) => x.name === c.name)
                  return (
                    <Table.Tr key={c.name}>
                      <Table.Td>
                        <Text size="sm" fw={500} component={Link} to={`/platform/${cluster.id}/${c.name}`} c="inherit">
                          {c.title}
                        </Text>
                        <Text size="xs" c="dimmed">
                          {c.description}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm" ff="monospace">
                          {c.installed}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        {healthBadge(h, true)}
                        {h && h.workloads.length > 0 && !h.ready && (
                          <Text size="xs" c="dimmed" mt={2}>
                            {h.workloads
                              .filter((w) => w.ready < w.desired)
                              .map((w) => `${w.name} ${w.ready}/${w.desired}`)
                              .join(', ')}
                          </Text>
                        )}
                      </Table.Td>
                      <Table.Td ta="right">
                        {c.portal && (
                          <Button
                            component="a"
                            href={`/portal/${cluster.id}/${c.name}/`}
                            target="_blank"
                            rel="noopener"
                            size="xs"
                            variant="light"
                            rightSection={<IconExternalLink size={14} />}
                          >
                            Open
                          </Button>
                        )}
                      </Table.Td>
                    </Table.Tr>
                  )
                })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </Card>
  )
}

export function PlatformPage() {
  const { data: clusters, isPending, isError, error } = useClusters()
  return (
    <Stack>
      <div>
        <Title order={2}>Platform</Title>
        <Text c="dimmed">
          The software minikloud runs on every cluster, and whether it is running now.
        </Text>
      </div>
      {isPending && <Loader />}
      {isError && <Alert color="red">{error.message}</Alert>}
      {clusters?.length === 0 && (
        <Card withBorder padding="xl">
          <Text c="dimmed">Create a cluster to set up the platform on it.</Text>
        </Card>
      )}
      {clusters?.map((c) => <ClusterPlatform key={c.id} cluster={c} />)}
    </Stack>
  )
}
