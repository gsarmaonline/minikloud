import { Alert, Badge, Button, Card, Collapse, Group, Loader, Stack, Table, Text, Title, Tooltip } from '@mantine/core'

import { useDisclosure } from '@mantine/hooks'
import { IconChevronDown, IconChevronRight } from '@tabler/icons-react'

import type { CapabilityCell, ResourceKind } from '../api'
import { Link } from 'react-router'

import { useAttachments, useResources } from '../apps'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { ResourcesList } from '../components/apps/ResourcesList'
import { ImportedSection } from '../components/imports/ImportedSection'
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

/** What each provider offers for each kind of storage. Reference, so it starts closed. */
function Offers() {
  const [open, { toggle }] = useDisclosure(false)
  const { data, isLoading, error } = useCapabilities()
  const at = (k: ResourceKind, p: string) => data?.map.find((c) => c.kind === k && c.provider === p)

  return (
    <Stack gap="xs">
      <div>
        <Button variant="subtle" size="compact-sm" onClick={toggle} px={0}
          leftSection={open ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />}>
          What each cloud provider offers
        </Button>
      </div>
      <Collapse expanded={open}>
        <Stack gap="xs">
          <Text size="sm" c="dimmed">
            What minikloud does when an app asks for a kind of storage under <code>resources:</code>. A managed service
            is made by a Terraform module. <b>Runs in the cluster</b>: the provider has no managed service, so it runs
            as a pod. <b>Not offered</b>: the spec is refused. Tested: the module was run against a stand-in for the
            cloud, or not run yet.
          </Text>
          {isLoading && <Loader size="sm" />}
          {(error || (!isLoading && !data)) && <Alert color="red">Could not load what the providers offer.</Alert>}
          {data && (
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
          )}
        </Stack>
      </Collapse>
    </Stack>
  )
}

/**
 * The data services and cloud resources an app can ask for, and which
 * provider offers which. The map comes from the modules minikloud carries.
 */
export function StoragePage() {
  const resources = useResources()
  const attachments = useAttachments()

  return (
    <Stack gap="md">
      <div>
        <Title order={2}>Storage</Title>
        <Text c="dimmed" size="sm">
          Databases and caches that run inside your clusters, and the databases, Redis, buckets and DNS records that
          Terraform makes in a cloud account. Both are given to an app as variables.
        </Text>
      </div>
      <Card withBorder padding={0}>
        <Group p="md" gap="xs">
          <Text fw={600}>Running in your clusters</Text>
          {attachments.data && <Badge variant="light">{attachments.data.length}</Badge>}
        </Group>
        {attachments.data && attachments.data.length > 0 ? (
          <Table.ScrollContainer minWidth={560}>
            <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Name</Table.Th>
                  <Table.Th>Engine</Table.Th>
                  <Table.Th>App</Table.Th>
                  <Table.Th>Cluster</Table.Th>
                  <Table.Th>Status</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {attachments.data.map((a) => (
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
                      <Text component={Link} to={`/clusters/${a.cluster_id}`} size="sm" c="dimmed">
                        {a.cluster_name}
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
        ) : (
          <Text size="sm" c="dimmed" px="md" pb="md">
            None. An app gets a Postgres or Redis in its cluster with an <code>attachments:</code> entry in its spec.
          </Text>
        )}
      </Card>
      <Card withBorder padding={0}>
        <Group p="md">
          <Text fw={600}>Made in a cloud account</Text>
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
      <ImportedSection kind="database" />
      <ImportedSection kind="cache" />
      <ImportedSection kind="bucket" />
      <Text size="xs" c="dimmed">
        Add one to an app's spec under <code>resources:</code> with a <code>kind</code> and a cloud <code>account</code>.
        A kind a provider does not offer is refused when the spec is saved.
      </Text>
      <Offers />
    </Stack>
  )
}
