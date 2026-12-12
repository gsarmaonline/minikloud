import { Badge, Button, Card, Group, SimpleGrid, Stack, Table, Text, ThemeIcon, Title, UnstyledButton } from '@mantine/core'
import {
  IconAlertTriangle,
  IconApps,
  IconCircleCheck,
  IconDatabase,
  IconPlus,
  IconServer,
  IconTopologyStar3,
} from '@tabler/icons-react'
import { useQuery } from '@tanstack/react-query'
import type { ComponentType } from 'react'
import { Link } from 'react-router'

import { api } from '../api'
import { useCurrentUser } from '../auth'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { appLabel } from '../appgroups'
import { useApps, useResources } from '../apps'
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

type Stat = {
  label: string
  to: string
  value: number | string
  hint?: string
  /** Something is wrong: the card says so. */
  warn?: boolean
  icon: ComponentType<{ size?: number; stroke?: number }>
}

function StatCard({ label, to, value, hint, warn, icon: Icon }: Stat) {
  return (
    <UnstyledButton component={Link} to={to} aria-label={`${label}: ${value}`} className="mk-hover-card">
      <Card withBorder padding="lg" h="100%">
        <Group justify="space-between">
          <Text size="sm" c="dimmed" fw={500}>
            {label}
          </Text>
          <ThemeIcon variant="light" color={warn ? 'red' : 'blue'} size="lg" radius="md">
            <Icon size={20} stroke={1.5} />
          </ThemeIcon>
        </Group>
        <Text fz={32} fw={700} mt="sm" lh={1.1}>
          {value}
        </Text>
        <Text size="sm" c={warn ? 'red' : 'dimmed'} mt={4} mih={20}>
          {hint ?? ' '}
        </Text>
      </Card>
    </UnstyledButton>
  )
}

function appPath(apps: { id: number; name: string }[], name: string) {
  const app = apps.find((a) => a.name === name)
  return app ? `/apps/${app.id}` : '/storage'
}

type Attention = { key: string; to: string; title: string; detail: string }

export function OverviewPage() {
  const { data: user } = useCurrentUser()
  const nodes = useNodes()
  const clusters = useClusters()
  const apps = useApps()
  const resources = useResources()

  const nodeList = nodes.data ?? []
  const clusterList = clusters.data ?? []
  const appList = apps.data ?? []
  const resourceList = resources.data ?? []

  const online = nodeList.filter((n) => n.status === 'online').length
  const offline = nodeList.filter((n) => n.status === 'offline')
  const running = clusterList.filter((c) => c.servers > 0).length
  const deployed = appList.filter((a) => a.status === 'deployed').length
  const failed = appList.filter((a) => a.status === 'failed')
  const deploying = appList.filter((a) => a.status === 'deploying').length
  const badResources = resourceList.filter((r) => r.status === 'failed' || r.status === 'drifted')

  const attention: Attention[] = [
    ...offline.map((n) => ({
      key: `node-${n.id}`,
      to: '/nodes',
      title: `Node ${n.name} is offline`,
      detail: n.last_error ?? 'It did not answer the last check.',
    })),
    ...failed.map((a) => ({
      key: `app-${a.id}`,
      to: `/apps/${a.id}`,
      title: `${appLabel(a)} failed to deploy`,
      detail: a.problem ?? 'Open the app to read the deploy log.',
    })),
    ...badResources.map((r) => ({
      key: `res-${r.app}-${r.name}`,
      to: appPath(appList, r.app),
      title: `${r.app}/${r.name} is ${r.status}`,
      detail: r.message ?? (r.status === 'drifted' ? 'The cloud differs from what the spec asks for.' : 'The last run failed.'),
    })),
  ]

  const stats: Stat[] = [
    {
      label: 'Nodes',
      to: '/nodes',
      value: nodes.data ? nodeList.length : '—',
      hint: nodes.data ? (offline.length > 0 ? `${offline.length} offline` : `${online} online`) : undefined,
      warn: offline.length > 0,
      icon: IconServer,
    },
    {
      label: 'Clusters',
      to: '/clusters',
      value: clusters.data ? clusterList.length : '—',
      hint: clusters.data ? `${running} running` : undefined,
      icon: IconTopologyStar3,
    },
    {
      label: 'Apps',
      to: '/apps',
      value: apps.data ? appList.length : '—',
      hint: apps.data
        ? failed.length > 0
          ? `${failed.length} failed`
          : deploying > 0
            ? `${deploying} deploying`
            : `${deployed} deployed`
        : undefined,
      warn: failed.length > 0,
      icon: IconApps,
    },
    {
      label: 'Storage',
      to: '/storage',
      value: resources.data ? resourceList.length : '—',
      hint: resources.data
        ? badResources.length > 0
          ? `${badResources.length} need attention`
          : resourceList.length === 0
            ? 'none in the cloud yet'
            : 'all in step'
        : undefined,
      warn: badResources.length > 0,
      icon: IconDatabase,
    },
  ]

  const recent = [...appList]
    .sort((a, b) => (b.deployed_at ?? b.created_at).localeCompare(a.deployed_at ?? a.created_at))
    .slice(0, 6)
  const empty = nodes.data && nodeList.length === 0

  return (
    <Stack gap="lg">
      <Group justify="space-between">
        <div>
          <Title order={2}>Overview</Title>
          <Text c="dimmed">Welcome back, {user?.username}.</Text>
        </div>
        <Group>
          <ApiStatus />
          <Button component={Link} to="/apps/import" leftSection={<IconPlus size={16} />} variant="default">
            New app
          </Button>
        </Group>
      </Group>

      <SimpleGrid cols={{ base: 1, sm: 2, lg: 4 }}>
        {stats.map((s) => (
          <StatCard key={s.label} {...s} />
        ))}
      </SimpleGrid>

      {empty ? (
        <Card withBorder padding="xl">
          <Stack gap="xs" align="flex-start">
            <Title order={4}>Start with a server</Title>
            <Text c="dimmed" maw={560}>
              Add a machine you can reach over SSH, turn it into a cluster, then deploy an app to it. Or create servers
              at a cloud provider from the cluster page.
            </Text>
            <Button component={Link} to="/nodes">
              Add a node
            </Button>
          </Stack>
        </Card>
      ) : (
        <SimpleGrid cols={{ base: 1, lg: 2 }} verticalSpacing="lg">
          <Card withBorder padding="lg">
            <Group justify="space-between" mb="sm">
              <Title order={4}>Needs attention</Title>
              {attention.length > 0 && <Badge color="red">{attention.length}</Badge>}
            </Group>
            {attention.length === 0 ? (
              <Group gap="xs">
                <ThemeIcon color="green" variant="light" radius="xl" size="sm">
                  <IconCircleCheck size={14} />
                </ThemeIcon>
                <Text c="dimmed">Nothing needs you right now.</Text>
              </Group>
            ) : (
              <Stack gap="xs">
                {attention.map((a) => (
                  <UnstyledButton key={a.key} component={Link} to={a.to} className="mk-hover-card">
                    <Group wrap="nowrap" align="flex-start" gap="sm" p="xs">
                      <ThemeIcon color="red" variant="light" size="sm" mt={2}>
                        <IconAlertTriangle size={14} />
                      </ThemeIcon>
                      <div style={{ minWidth: 0 }}>
                        <Text fw={600} size="sm">
                          {a.title}
                        </Text>
                        <Text size="xs" c="dimmed" lineClamp={2}>
                          {a.detail}
                        </Text>
                      </div>
                    </Group>
                  </UnstyledButton>
                ))}
              </Stack>
            )}
          </Card>

          <Card withBorder padding="lg">
            <Group justify="space-between" mb="sm">
              <Title order={4}>Recent apps</Title>
              <Button component={Link} to="/apps" variant="subtle" size="compact-sm">
                All apps
              </Button>
            </Group>
            {recent.length === 0 ? (
              <Text c="dimmed">No apps yet. Import a Compose file or a Git repository to deploy one.</Text>
            ) : (
              <Table highlightOnHover verticalSpacing="xs">
                <Table.Tbody>
                  {recent.map((a) => (
                    <Table.Tr key={a.id}>
                      <Table.Td>
                        <Text component={Link} to={`/apps/${a.id}`} fw={600} c="inherit" size="sm">
                          {appLabel(a)}
                        </Text>
                        <Text size="xs" c="dimmed">
                          <Text component={Link} to={`/clusters/${a.cluster_id}`} span inherit c="dimmed">
                            {a.cluster_name}
                          </Text>
                          {a.environment ? ` · ${a.environment}` : ''}
                        </Text>
                      </Table.Td>
                      <Table.Td ta="right">
                        <AppStatusBadge status={a.status} />
                      </Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            )}
          </Card>

          <Card withBorder padding="lg" style={{ gridColumn: '1 / -1' }}>
            <Group justify="space-between" mb="sm">
              <Title order={4}>Clusters</Title>
              <Button component={Link} to="/clusters" variant="subtle" size="compact-sm">
                All clusters
              </Button>
            </Group>
            {clusterList.length === 0 ? (
              <Text c="dimmed">No clusters yet. Create one from your nodes.</Text>
            ) : (
              <Table highlightOnHover verticalSpacing="xs">
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th>Cluster</Table.Th>
                    <Table.Th>Nodes</Table.Th>
                    <Table.Th>Apps</Table.Th>
                    <Table.Th ta="right">Status</Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {clusterList.map((c) => (
                    <Table.Tr key={c.id}>
                      <Table.Td>
                        <Text component={Link} to={`/clusters/${c.id}`} fw={600} c="inherit" size="sm">
                          {c.name}
                        </Text>
                        {c.kind === 'kubeconfig' && (
                          <Text size="xs" c="dimmed">
                            existing cluster
                          </Text>
                        )}
                      </Table.Td>
                      <Table.Td>{c.node_count}</Table.Td>
                      <Table.Td>{appList.filter((a) => a.cluster_id === c.id).length}</Table.Td>
                      <Table.Td ta="right">
                        <Badge variant="light" color={c.servers > 0 || c.kind === 'kubeconfig' ? 'green' : 'gray'}>
                          {c.servers > 0 || c.kind === 'kubeconfig' ? 'running' : 'no server'}
                        </Badge>
                      </Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            )}
          </Card>
        </SimpleGrid>
      )}
    </Stack>
  )
}
