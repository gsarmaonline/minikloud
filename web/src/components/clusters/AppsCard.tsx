import { Anchor, Badge, Card, Group, Loader, Table, Text } from '@mantine/core'
import { Link } from 'react-router'

import { appLabel } from '../../appgroups'
import { useApps } from '../../apps'
import { formatRelative } from '../../format'
import { AppStatusBadge } from '../apps/AppStatusBadge'

/** The apps that run in one cluster. */
export function AppsCard({ clusterId }: { clusterId: number }) {
  const { data, isPending } = useApps()
  const apps = data?.filter((a) => a.cluster_id === clusterId) ?? []

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="md">
        <Group gap="xs">
          <Text fw={600}>Apps</Text>
          {data && <Badge variant="light">{apps.length}</Badge>}
        </Group>
        {apps.length > 0 && (
          <Anchor component={Link} to={`/apps?cluster=${clusterId}`} size="sm">
            Open in Apps
          </Anchor>
        )}
      </Group>
      {isPending && <Loader m="md" size="sm" />}
      {data && apps.length === 0 && (
        <Text c="dimmed" size="sm" px="md" pb="md">
          Nothing runs here yet.
        </Text>
      )}
      {apps.length > 0 && (
        <Table.ScrollContainer minWidth={480}>
          <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Environment</Table.Th>
                <Table.Th>Status</Table.Th>
                <Table.Th>Deployed</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {apps.map((a) => (
                <Table.Tr key={a.id}>
                  <Table.Td>
                    <Text component={Link} to={`/apps/${a.id}`} fw={600} size="sm" c="inherit">
                      {appLabel(a)}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    {a.environment ? <Badge variant="light">{a.environment}</Badge> : <Text size="sm" c="dimmed">–</Text>}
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
      )}
    </Card>
  )
}
