import { Alert, Anchor, Badge, Button, Card, Checkbox, Code, Group, Loader, Modal, ScrollArea, Stack, Table, Text, Title } from '@mantine/core'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useParams } from 'react-router'

import { api, type ClusterApp } from '../api'
import { NodeRows, ReadOnlyBadge } from '../components/imports/ImportedNodes'
import { ImportState } from '../components/imports/ImportedSection'
import { useImports } from '../imports'

type Target = { namespace: string; pod: string; container: string }

function Logs({ id, target, onClose }: { id: number; target: Target | null; onClose: () => void }) {
  const logs = useQuery({
    queryKey: ['imports', 'cluster', id, 'logs', target],
    queryFn: () => api.importedClusterLogs(id, target!.namespace, target!.pod, target!.container),
    enabled: target !== null,
    retry: false,
  })
  return (
    <Modal opened={target !== null} onClose={onClose} size="90%" title={target && `${target.pod} · ${target.container}`}>
      {logs.isLoading && <Loader size="sm" />}
      {logs.error && <Alert color="red">{logs.error.message}</Alert>}
      {logs.data && (
        <ScrollArea.Autosize mah="65vh">
          <Code block>{logs.data.logs || 'This container has written nothing.'}</Code>
        </ScrollArea.Autosize>
      )}
      <Group justify="flex-end" mt="sm">
        <Button variant="default" loading={logs.isFetching} onClick={() => void logs.refetch()}>
          Reload
        </Button>
      </Group>
    </Modal>
  )
}

function App({ app, onLogs }: { app: ClusterApp; onLogs: (t: Target) => void }) {
  return (
    <Card withBorder padding="md">
      <Group gap="xs" mb={6}>
        <Text fw={600}>{app.name}</Text>
        <Badge variant="outline" color="gray" tt="none">
          {app.namespace}
        </Badge>
      </Group>
      <Stack gap={4}>
        {app.workloads.map((w) => (
          <Group key={`${w.kind}/${w.name}`} gap="xs">
            <Badge variant="light" color={w.ready >= w.desired ? 'green' : 'yellow'}>
              {w.ready}/{w.desired} ready
            </Badge>
            <Text size="sm">
              {w.kind} {w.name}
            </Text>
            <Text size="xs" c="dimmed" ff="monospace">
              {w.images.join(', ')}
            </Text>
          </Group>
        ))}
      </Stack>
      {app.pods.length > 0 && (
        <Table.ScrollContainer minWidth={620} mt="xs">
          <Table verticalSpacing={6}>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Pod</Table.Th>
                <Table.Th>Status</Table.Th>
                <Table.Th>Restarts</Table.Th>
                <Table.Th>Node</Table.Th>
                <Table.Th>Logs</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {app.pods.map((p) => (
                <Table.Tr key={p.name}>
                  <Table.Td>
                    <Text size="sm" ff="monospace">
                      {p.name}
                    </Text>
                  </Table.Td>
                  <Table.Td>{p.phase}</Table.Td>
                  <Table.Td>{p.restarts}</Table.Td>
                  <Table.Td>{p.node}</Table.Td>
                  <Table.Td>
                    <Group gap="xs">
                      {p.containers.map((c) => (
                        <Anchor key={c} component="button" size="sm" onClick={() => onLogs({ namespace: app.namespace, pod: p.name, container: c })}>
                          {c}
                        </Anchor>
                      ))}
                    </Group>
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

/** A cluster imported from a cloud account: its nodes, and what runs in it. All of it read-only. */
export function ImportedClusterPage() {
  const id = Number(useParams().id)
  const clusters = useImports('cluster')
  const cluster = clusters.data?.find((c) => c.id === id)
  const apps = useQuery({
    queryKey: ['imports', 'cluster', id, 'apps'],
    queryFn: () => api.importedClusterApps(id),
    enabled: cluster !== undefined,
    retry: false,
  })
  const [system, setSystem] = useState(false)
  const [target, setTarget] = useState<Target | null>(null)

  if (clusters.isLoading) return <Loader />
  if (!cluster)
    return (
      <Text>
        This cluster is not imported. <Link to="/clusters">Back to clusters</Link>
      </Text>
    )
  const isSystem = (a: ClusterApp) => a.namespace.startsWith('kube-')
  const shown = (apps.data ?? []).filter((a) => system || !isSystem(a))
  const hidden = (apps.data ?? []).filter(isSystem).length

  return (
    <Stack>
      <div>
        <Group gap="sm">
          <Title order={2}>{cluster.name}</Title>
          <ReadOnlyBadge />
          <Badge variant="light" tt="none">
            {cluster.account} · external
          </Badge>
        </Group>
        <Group gap="xs" mt={4}>
          <Text size="sm" c="dimmed">
            EKS {cluster.details.version} · {cluster.region}
          </Text>
          <ImportState item={cluster} />
        </Group>
      </div>
      <Text size="sm" c="dimmed">
        This cluster was imported. minikloud shows what is in it and does not deploy to it or change it.
      </Text>
      {cluster.status !== 'ok' && cluster.message && <Alert color={cluster.status === 'missing' ? 'red' : 'yellow'}>{cluster.message}</Alert>}

      <Title order={4}>Nodes</Title>
      {cluster.nodes.length > 0 ? (
        <Card withBorder padding={0}>
          <NodeRows clusters={[cluster]} />
        </Card>
      ) : (
        <Text size="sm" c="dimmed">
          No nodes have been read from this cluster.
        </Text>
      )}

      <Group justify="space-between">
        <Title order={4}>Apps</Title>
        {hidden > 0 && <Checkbox label={`Show ${hidden} in kube-* namespaces`} checked={system} onChange={(e) => setSystem(e.currentTarget.checked)} />}
      </Group>
      {apps.isLoading && <Loader size="sm" />}
      {apps.error && <Alert color="yellow">{apps.error.message}</Alert>}
      {apps.data && shown.length === 0 && (
        <Text size="sm" c="dimmed">
          Nothing is running here{hidden > 0 ? ' outside the kube-* namespaces' : ''}.
        </Text>
      )}
      {shown.map((a) => (
        <App key={`${a.namespace}/${a.name}`} app={a} onLogs={setTarget} />
      ))}
      <Logs id={id} target={target} onClose={() => setTarget(null)} />
    </Stack>
  )
}
