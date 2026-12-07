import { Alert, Button, Card, Group, Loader, Stack, Table, Text, Title } from '@mantine/core'
import { IconFileImport } from '@tabler/icons-react'
import { Link } from 'react-router'

import { useApps } from '../apps'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { formatRelative } from '../format'

export function AppsPage() {
  const { data: apps, isPending, isError, error } = useApps()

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
        {importButton}
      </Group>

      {isPending && <Loader />}
      {isError && <Alert color="red">{error.message}</Alert>}
      {apps?.length === 0 && (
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
