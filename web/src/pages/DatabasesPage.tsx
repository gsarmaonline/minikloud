import { Alert, Badge, Card, Group, Loader, Stack, Table, Text, Title, Tooltip } from '@mantine/core'

import type { CapabilityCell, ResourceKind } from '../api'
import { useResources } from '../apps'
import { ResourcesList } from '../components/apps/ResourcesList'
import { useCapabilities } from '../clusters'

const KIND: Record<ResourceKind, string> = {
  postgres: 'PostgreSQL',
  mysql: 'MySQL',
  redis: 'Redis',
  bucket: 'Object storage',
  dns: 'DNS records',
}

const TESTED = {
  real: { color: 'green', label: 'tested for real' },
  double: { color: 'yellow', label: 'tested against a stand-in' },
  none: { color: 'gray', label: 'not run yet' },
} as const

/** What a provider offers for one kind, in a table cell. */
function Offer({ cell }: { cell: CapabilityCell }) {
  const managed = cell.modules ?? []
  if (managed.length === 0 && !cell.in_cluster) {
    return (
      <Text size="sm" c="dimmed">
        not offered
      </Text>
    )
  }
  return (
    <Stack gap={4}>
      {managed.map((id) => (
        <Group key={id} gap={6} wrap="nowrap">
          <Badge variant="light">{id}</Badge>
          {cell.tested && (
            <Tooltip label={TESTED[cell.tested].label}>
              <Badge variant="outline" color={TESTED[cell.tested].color}>
                {TESTED[cell.tested].label}
              </Badge>
            </Tooltip>
          )}
        </Group>
      ))}
      {managed.length === 0 && cell.in_cluster && (
        <Badge variant="light" color="gray">
          runs in the cluster
        </Badge>
      )}
    </Stack>
  )
}

/**
 * The data services and cloud resources an app can ask for, and which
 * provider offers which. The map comes from the modules minikloud carries.
 */
export function DatabasesPage() {
  const { data, isLoading, error } = useCapabilities()
  const resources = useResources()
  if (isLoading) return <Loader />
  if (error || !data) return <Alert color="red">Could not load what the providers offer.</Alert>
  const at = (k: ResourceKind, p: string) => data.map.find((c) => c.kind === k && c.provider === p)

  return (
    <Stack gap="md">
      <div>
        <Title order={2}>Databases and resources</Title>
        <Text c="dimmed" size="sm">
          Managed databases, Redis, buckets and DNS records, made by Terraform in a cloud account and given to an app as
          variables. Where a provider offers nothing, Postgres and Redis run inside the cluster.
        </Text>
      </div>
      <Card withBorder padding={0}>
        <Table>
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Kind</Table.Th>
              {data.providers.map((p) => (
                <Table.Th key={p} tt="capitalize">
                  {p}
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {data.kinds.map((k) => (
              <Table.Tr key={k}>
                <Table.Td fw={500}>{KIND[k]}</Table.Td>
                {data.providers.map((p) => {
                  const cell = at(k, p)
                  return <Table.Td key={p}>{cell ? <Offer cell={cell} /> : null}</Table.Td>
                })}
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </Card>
      <Card withBorder padding={0}>
        <Group p="md">
          <Text fw={600}>Made for your apps</Text>
        </Group>
        {resources.data && resources.data.length > 0 ? (
          <ResourcesList resources={resources.data} showApp />
        ) : (
          <Text size="sm" c="dimmed" px="md" pb="md">
            Nothing yet. Resources appear here once an app that asks for one is deployed, and stay when the app goes
            away, until you destroy them.
          </Text>
        )}
      </Card>
      <Text size="xs" c="dimmed">
        Add one to an app's spec under <code>resources:</code> with a <code>kind</code> and a cloud <code>account</code>.
        A kind a provider does not offer is refused when the spec is saved.
      </Text>
    </Stack>
  )
}
