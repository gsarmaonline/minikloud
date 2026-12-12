import { Alert, Anchor, Badge, Button, Card, Group, Loader, SegmentedControl, Select, Stack, Switch, Table, Text, Title } from '@mantine/core'
import { IconFileImport, IconPlus } from '@tabler/icons-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'

import { useApps, useDeleteEnvironment, useEnvironments, useSetEnvironmentProtected } from '../apps'
import { NewEnvironmentModal } from '../components/apps/EnvironmentModals'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { useClusters } from '../clusters'
import { formatRelative } from '../format'
import { groupApps, groupStatus, latestDeploy, statusColor } from '../appgroups'

export function AppsPage() {
  const { data: all, isPending, isError, error } = useApps()
  const { data: envs } = useEnvironments()
  const [filter, setFilter] = useState('all')
  const { data: clusters } = useClusters()
  const [params, setParams] = useSearchParams()
  const cluster = params.get('cluster') ?? ''
  const setCluster = (v: string | null) => setParams(v ? { cluster: v } : {}, { replace: true })
  const [newEnv, setNewEnv] = useState(false)
  const setProtected = useSetEnvironmentProtected()
  const removeEnv = useDeleteEnvironment()
  const selected = envs?.find((e) => e.name === filter)
  const apps = all
    ?.filter((a) => filter === 'all' || (a.environment ?? '') === filter)
    .filter((a) => !cluster || String(a.cluster_id) === cluster)
  const groups = apps ? groupApps(apps) : undefined

  const importButton = (
    <Button component={Link} to="/apps/import" leftSection={<IconFileImport size={16} />}>
      Import from compose
    </Button>
  )

  return (
    <Stack>
      <Group justify="space-between">
        <div>
          <Title order={2}>Apps</Title>
          <Text c="dimmed">Apps deployed to your clusters.</Text>
        </div>
        <Group gap="xs">
          <Button variant="default" leftSection={<IconPlus size={16} />} onClick={() => setNewEnv(true)}>
            New environment
          </Button>
          {importButton}
        </Group>
      </Group>
      <NewEnvironmentModal opened={newEnv} onClose={() => setNewEnv(false)} />

      {clusters && clusters.length > 1 && (
        <Select
          w={240}
          placeholder="All clusters"
          clearable
          aria-label="Cluster"
          value={cluster || null}
          onChange={setCluster}
          data={clusters.map((c) => ({ value: String(c.id), label: c.name }))}
        />
      )}

      {envs && envs.length > 0 && (
        <SegmentedControl
          value={filter}
          onChange={setFilter}
          data={[{ value: 'all', label: 'All' }, ...envs.map((e) => ({ value: e.name, label: `${e.protected ? '🔒 ' : ''}${e.name} (${e.apps})` }))]}
        />
      )}
      {selected && (
        <Group>
          <Switch
            label="Protected"
            description="Changes to its apps need their name typed; a push does not deploy."
            checked={selected.protected}
            disabled={setProtected.isPending}
            onChange={(e) => setProtected.mutate({ id: selected.id, isProtected: e.currentTarget.checked })}
          />
          {selected.apps === 0 && (
            <Button variant="subtle" color="red" size="xs" loading={removeEnv.isPending} onClick={() => removeEnv.mutate(selected.id, { onSuccess: () => setFilter('all') })}>
              Delete environment
            </Button>
          )}
        </Group>
      )}

      {isPending && <Loader />}
      {isError && <Alert color="red">{error.message}</Alert>}
      {all?.length === 0 && (
        <Card withBorder padding="xl">
          <Stack align="flex-start">
            <Title order={4}>No apps yet</Title>
            <Text c="dimmed" size="sm">
              Import a docker-compose file. minikloud converts it to an app, shows what it changed, and deploys it
              to a cluster that has the platform applied.
            </Text>
            {importButton}
          </Stack>
        </Card>
      )}

      {all && all.length > 0 && groups?.length === 0 && (
        <Text c="dimmed" size="sm">
          No apps match.
        </Text>
      )}

      {groups && groups.length > 0 && (
        <Card withBorder padding={0}>
          <Table.ScrollContainer minWidth={560}>
            <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Name</Table.Th>
                  <Table.Th>Environments</Table.Th>
                  <Table.Th>Cluster</Table.Th>
                  <Table.Th>Status</Table.Th>
                  <Table.Th>Deployed</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {groups.map((g) => {
                  const clusters = [...new Map(g.apps.map((a) => [a.cluster_id, a.cluster_name])).entries()]
                  const deployed = latestDeploy(g.apps)
                  return (
                    <Table.Tr key={g.apps[0].id}>
                      <Table.Td>
                        <Text component={Link} to={`/apps/${g.apps[0].id}`} fw={600} size="sm" c="inherit">
                          {g.name}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        {g.environments ? (
                          <Group gap={6}>
                            {g.apps.map((a) => (
                              <Badge
                                key={a.id}
                                component={Link}
                                to={`/apps/${a.id}`}
                                variant="light"
                                color={statusColor[a.status]}
                                style={{ cursor: 'pointer' }}
                                title={`${a.status} on ${a.cluster_name}`}
                              >
                                {a.environment}
                                {clusters.length > 1 ? ` · ${a.cluster_name}` : ''}
                                {a.protected ? ' 🔒' : ''}
                              </Badge>
                            ))}
                          </Group>
                        ) : (
                          <Text size="sm" c="dimmed">–</Text>
                        )}
                      </Table.Td>
                      <Table.Td>
                        <Group gap={6}>
                          {clusters.map(([id, name]) => (
                            <Anchor key={id} component={Link} to={`/clusters/${id}`} size="sm" c="dimmed">
                              {name}
                            </Anchor>
                          ))}
                        </Group>
                      </Table.Td>
                      <Table.Td>
                        <AppStatusBadge status={groupStatus(g.apps)} />
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm" c="dimmed">
                          {deployed ? formatRelative(deployed) : 'never'}
                        </Text>
                      </Table.Td>
                    </Table.Tr>
                  )
                })}
              </Table.Tbody>
            </Table>
          </Table.ScrollContainer>
        </Card>
      )}
    </Stack>
  )
}
