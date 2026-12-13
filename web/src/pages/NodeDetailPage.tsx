import { Alert, Anchor, Button, Card, Code, Group, Loader, SimpleGrid, Stack, Tabs, Text, Title } from '@mantine/core'
import { IconArrowLeft, IconRefresh, IconTerminal2 } from '@tabler/icons-react'
import { lazy, Suspense } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'

import { formatDisk, formatMemory, formatRelative, formatUptime } from '../format'
import { NodeStatusBadge } from '../components/nodes/NodeStatusBadge'
import { NODE_CHARTS, UsagePanel } from '../components/metrics/UsagePanel'
import { useClusters } from '../clusters'
import { useCheckNode, useNodes } from '../nodes'

const Terminal = lazy(() => import('../components/nodes/Terminal'))

function Field({ label, value }: { label: string; value?: string | number | null }) {
  return (
    <div>
      <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
        {label}
      </Text>
      <Text size="sm">{value || '—'}</Text>
    </div>
  )
}

/** One machine: what it is, and how busy it has been. */
export function NodeDetailPage() {
  const id = Number(useParams().id)
  const { data: nodes, isPending } = useNodes()
  const clusters = useClusters().data
  const check = useCheckNode()
  const node = nodes?.find((n) => n.id === id)
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') ?? 'overview'

  if (isPending) return <Loader />
  if (!node) return <Alert color="red">No such node.</Alert>
  const cluster = clusters?.find((c) => c.id === node.cluster_id)

  return (
    <Stack>
      <Anchor component={Link} to="/nodes" size="sm">
        <Group gap={4}>
          <IconArrowLeft size={14} /> Nodes
        </Group>
      </Anchor>
      <Group justify="space-between">
        <Group gap="sm">
          <Title order={2}>{node.name}</Title>
          <NodeStatusBadge node={node} />
          {cluster && (
            <Text c="dimmed">
              in{' '}
              <Anchor component={Link} to={`/clusters/${cluster.id}`} c="dimmed" td="underline">
                {cluster.name}
              </Anchor>
              {node.k3s.role && ` · k3s ${node.k3s.role}`}
            </Text>
          )}
        </Group>
        <Group gap="xs">
          <Button variant="default" leftSection={<IconRefresh size={16} />} loading={check.isPending} onClick={() => check.mutate(node.id)}>
            Check now
          </Button>
          <Button
            leftSection={<IconTerminal2 size={16} />}
            disabled={node.status !== 'online'}
            onClick={() => setParams({ tab: 'terminal' }, { replace: true })}
          >
            Terminal
          </Button>
        </Group>
      </Group>

      {node.last_error && (
        <Alert color="red" title="Last check failed">
          {node.last_error}
        </Alert>
      )}
      {node.warnings.length > 0 && (
        <Alert color="orange" title="Check this node">
          {node.warnings.map((w) => (
            <Text size="sm" key={w}>
              {w}
            </Text>
          ))}
        </Alert>
      )}

      <Tabs value={tab} onChange={(v) => setParams(v && v !== 'overview' ? { tab: v } : {}, { replace: true })} keepMounted={false}>
        <Tabs.List>
          <Tabs.Tab value="overview">Overview</Tabs.Tab>
          <Tabs.Tab value="terminal" disabled={node.status !== 'online'}>Terminal</Tabs.Tab>
        </Tabs.List>
        <Tabs.Panel value="overview" pt="md">
      <Stack>
      <Card withBorder padding="md">
        <SimpleGrid cols={{ base: 2, sm: 3, lg: 4 }}>
          <Field label="Address" value={`${node.username}@${node.host}:${node.port}`} />
          {node.public_host && <Field label="Public address" value={`${node.public_host} (the address app domains point at; SSH is reached on the tailnet)`} />}
          <Field label="Last checked" value={formatRelative(node.last_checked_at)} />
          <Field
            label="SSH login"
            value={
              { minikloud_key: 'minikloud key', password: 'Password (encrypted)', private_key: 'Private key (encrypted)' }[
                node.auth_method
              ]
            }
          />
          <Field label="Hostname" value={node.facts.hostname} />
          <Field label="OS" value={node.facts.os} />
          <Field label="Kernel" value={node.facts.kernel} />
          <Field label="Architecture" value={node.facts.arch} />
          <Field label="CPUs" value={node.facts.cpus} />
          <Field label="Memory" value={formatMemory(node.facts.memory_mb)} />
          <Field label="Disk" value={formatDisk(node.facts.disk_free_mb, node.facts.disk_total_mb)} />
          <Field label="Uptime" value={formatUptime(node.facts.uptime_s)} />
          <Field label="Added" value={new Date(node.created_at).toLocaleString()} />
        </SimpleGrid>
        <Text size="xs" c="dimmed" tt="uppercase" fw={600} mt="md">
          Host key fingerprint
        </Text>
        {node.host_key_fingerprint ? (
          <Code>{node.host_key_fingerprint}</Code>
        ) : (
          <Text size="sm">Not recorded yet. It is saved on the first successful connection.</Text>
        )}
      </Card>

      <Title order={4}>Usage</Title>
      <UsagePanel subject={`node:${node.id}`} charts={NODE_CHARTS} />
      </Stack>
        </Tabs.Panel>
        <Tabs.Panel value="terminal" pt="md">
          <Suspense fallback={<Loader />}>
            <Terminal nodeId={node.id} />
          </Suspense>
        </Tabs.Panel>
      </Tabs>
    </Stack>
  )
}
