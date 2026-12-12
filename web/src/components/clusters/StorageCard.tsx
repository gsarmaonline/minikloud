import { Anchor, Badge, Card, Group, Loader, Table, Text } from '@mantine/core'
import { Link } from 'react-router'

import { useAttachments } from '../../apps'
import { AppStatusBadge } from '../apps/AppStatusBadge'

/** The databases, caches and buckets that run in one cluster. */
export function StorageCard({ clusterId }: { clusterId: number }) {
  const { data, isPending } = useAttachments()
  const items = data?.filter((a) => a.cluster_id === clusterId) ?? []

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="md">
        <Group gap="xs">
          <Text fw={600}>Storage</Text>
          {data && <Badge variant="light">{items.length}</Badge>}
        </Group>
        <Anchor component={Link} to="/storage" size="sm">
          All storage
        </Anchor>
      </Group>
      {isPending && <Loader m="md" size="sm" />}
      {data && items.length === 0 && (
        <Text c="dimmed" size="sm" px="md" pb="md">
          No databases, caches or buckets run in this cluster.
        </Text>
      )}
      {items.length > 0 && (
        <Table.ScrollContainer minWidth={480}>
          <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Engine</Table.Th>
                <Table.Th>App</Table.Th>
                <Table.Th>Status</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {items.map((a) => (
                <Table.Tr key={`${a.app_id}/${a.name}`}>
                  <Table.Td>
                    <Text component={Link} to={`/apps/${a.app_id}/data/${a.name}`} fw={500} size="sm" c="inherit">
                      {a.name}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Badge variant="light">{a.version ? `${a.engine} ${a.version}` : a.engine}</Badge>
                  </Table.Td>
                  <Table.Td>
                    <Text component={Link} to={`/apps/${a.app_id}`} size="sm" c="inherit">
                      {a.app}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <AppStatusBadge status={a.status} />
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
