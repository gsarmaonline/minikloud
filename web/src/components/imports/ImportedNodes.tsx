import { Badge, Card, Group, Table, Text } from '@mantine/core'
import { Link } from 'react-router'

import type { CloudImport } from '../../api'
import { useImports } from '../../imports'

export function ReadOnlyBadge() {
  return (
    <Badge variant="light" color="gray">
      read-only
    </Badge>
  )
}

/** The nodes of imported clusters, as they were when each cluster was last checked. */
export function NodeRows({ clusters, showCluster }: { clusters: CloudImport[]; showCluster?: boolean }) {
  return (
    <Table.ScrollContainer minWidth={820}>
      <Table verticalSpacing="sm" horizontalSpacing="md">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            {showCluster && <Table.Th>Cluster</Table.Th>}
            <Table.Th>Status</Table.Th>
            <Table.Th>Type</Table.Th>
            <Table.Th>CPU / Memory</Table.Th>
            <Table.Th>IP</Table.Th>
            <Table.Th>Node group</Table.Th>
            <Table.Th>Version</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {clusters.flatMap((c) =>
            c.nodes.map((n) => (
              <Table.Tr key={`${c.id}/${n.name}`}>
                <Table.Td>
                  <Group gap="xs">
                    <Text size="sm" fw={500}>
                      {n.name}
                    </Text>
                    <ReadOnlyBadge />
                  </Group>
                </Table.Td>
                {showCluster && (
                  <Table.Td>
                    <Text component={Link} to={`/clusters/imported/${c.id}`} size="sm">
                      {c.name}
                    </Text>
                  </Table.Td>
                )}
                <Table.Td>
                  <Badge variant="light" color={n.ready ? 'green' : 'red'}>
                    {n.ready ? 'ready' : 'not ready'}
                  </Badge>
                </Table.Td>
                <Table.Td>{n.instance_type}</Table.Td>
                <Table.Td>{[n.cpu && `${n.cpu} vCPU`, n.memory].filter(Boolean).join(' / ')}</Table.Td>
                <Table.Td>{n.ip}</Table.Td>
                <Table.Td>{n.group}</Table.Td>
                <Table.Td>{n.version}</Table.Td>
              </Table.Tr>
            )),
          )}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  )
}

/** For the Nodes page: every node of every imported cluster. Nothing when there are none. */
export function ImportedNodes() {
  const clusters = useImports('cluster')
  const withNodes = (clusters.data ?? []).filter((c) => c.nodes.length > 0)
  if (withNodes.length === 0) return null
  return (
    <Card withBorder padding={0}>
      <Group p="md" gap="xs">
        <Text fw={600}>Nodes in imported clusters</Text>
        <Badge variant="light">{withNodes.reduce((n, c) => n + c.nodes.length, 0)}</Badge>
        <ReadOnlyBadge />
      </Group>
      <NodeRows clusters={withNodes} showCluster />
    </Card>
  )
}
