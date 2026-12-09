import { Alert, Badge, Button, Card, Group, Loader, SegmentedControl, Stack, Table, Text, Title } from '@mantine/core'
import { IconFileImport, IconPlus } from '@tabler/icons-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { useApps, useEnvironments } from '../apps'
import { NewEnvironmentModal } from '../components/apps/EnvironmentModals'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { formatRelative } from '../format'

export function AppsPage() {
  const { data: all, isPending, isError, error } = useApps()
  const { data: envs } = useEnvironments()
  const [filter, setFilter] = useState('all')
  const [newEnv, setNewEnv] = useState(false)
  const apps = filter === 'all' ? all : all?.filter((a) => (a.environment ?? '') === filter)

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

      {envs && envs.length > 0 && (
        <SegmentedControl
          value={filter}
          onChange={setFilter}
          data={[{ value: 'all', label: 'All' }, ...envs.map((e) => ({ value: e.name, label: `${e.name} (${e.apps})` }))]}
        />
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

      {apps && apps.length > 0 && (
        <Card withBorder padding={0}>
          <Table.ScrollContainer minWidth={560}>
            <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Name</Table.Th>
                  <Table.Th>Environment</Table.Th>
                  <Table.Th>Cluster</Table.Th>
                  <Table.Th>Status</Table.Th>
                  <Table.Th>Deployed</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {apps.map((a) => (
                  <Table.Tr key={a.id}>
                    <Table.Td>
                      <Text component={Link} to={`/apps/${a.id}`} fw={600} size="sm" c="inherit">
                        {a.name}
                      </Text>
                    </Table.Td>
                    <Table.Td>{a.environment ? <Badge variant="light">{a.environment}</Badge> : <Text size="sm" c="dimmed">–</Text>}</Table.Td>
                    <Table.Td>
                      <Text component={Link} to={`/clusters/${a.cluster_id}`} size="sm" c="dimmed">
                        {a.cluster_name}
                      </Text>
                    </Table.Td>
                    <Table.Td>
                      <AppStatusBadge status={a.status} />
                    </Table.Td>
                    <Table.Td>
                      <Text size="sm" c="dimmed">
                        {a.deployed_at ? formatRelative(a.deployed_at) : 'never'}
                      </Text>
                    </Table.Td>
                  </Table.Tr>
                ))}
              </Table.Tbody>
            </Table>
          </Table.ScrollContainer>
        </Card>
      )}
    </Stack>
  )
}
