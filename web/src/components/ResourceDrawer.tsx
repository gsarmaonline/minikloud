import {
  Alert,
  Anchor,
  Code,
  Drawer,
  Group,
  Loader,
  ScrollArea,
  Stack,
  Table,
  Tabs,
  Text,
  Title,
} from '@mantine/core'
import { useQuery } from '@tanstack/react-query'

import { fetchResource, type Related } from '../api'
import { useDetail } from '../detail'
import { formatDateTime } from '../format'
import { StateBadge, TypeLabel } from './TypeBadge'

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Table.Tr>
      <Table.Th w={130} fw={500} c="dimmed">
        {label}
      </Table.Th>
      <Table.Td style={{ wordBreak: 'break-all' }}>{children}</Table.Td>
    </Table.Tr>
  )
}

function RelatedList({ items }: { items: Related[] }) {
  const open = useDetail((s) => s.open)
  if (items.length === 0) {
    return (
      <Text size="sm" c="dimmed">
        No relationships.
      </Text>
    )
  }
  return (
    <Table>
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Relation</Table.Th>
          <Table.Th>Resource</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {items.map((r) => (
          <Table.Tr key={`${r.direction}-${r.kind}-${r.arn}`}>
            <Table.Td>
              <Text size="sm" c="dimmed">
                {r.direction === 'out' ? r.kind : `${r.kind} (from)`}
              </Text>
            </Table.Td>
            <Table.Td>
              {r.known ? (
                <Stack gap={2}>
                  <Anchor size="sm" onClick={() => open(r.arn)}>
                    {r.name || r.arn}
                  </Anchor>
                  {r.type && <TypeLabel type={r.type} />}
                </Stack>
              ) : (
                <Text size="sm" c="dimmed" style={{ wordBreak: 'break-all' }}>
                  {r.arn} (not scanned)
                </Text>
              )}
            </Table.Td>
          </Table.Tr>
        ))}
      </Table.Tbody>
    </Table>
  )
}

export function ResourceDrawer() {
  const { arn, close } = useDetail()
  const { data, isPending, error } = useQuery({
    queryKey: ['resource', arn],
    queryFn: () => fetchResource(arn!),
    enabled: arn !== null,
  })

  return (
    <Drawer
      opened={arn !== null}
      onClose={close}
      position="right"
      size="xl"
      title={<Title order={4}>{data?.name ?? 'Resource'}</Title>}
      scrollAreaComponent={ScrollArea.Autosize}
    >
      {isPending && <Loader />}
      {error && <Alert color="red">{error.message}</Alert>}
      {data && (
        <Stack>
          <Group>
            <TypeLabel type={data.type} />
            <StateBadge state={data.state} deleted={!!data.deletedAt} />
          </Group>
          <Tabs defaultValue="overview" keepMounted={false}>
            <Tabs.List>
              <Tabs.Tab value="overview">Overview</Tabs.Tab>
              <Tabs.Tab value="related">Related ({data.related.length})</Tabs.Tab>
              <Tabs.Tab value="tags">Tags ({Object.keys(data.tags).length})</Tabs.Tab>
              <Tabs.Tab value="raw">Raw</Tabs.Tab>
            </Tabs.List>

            <Tabs.Panel value="overview" pt="md">
              <Table>
                <Table.Tbody>
                  <Field label="ARN">{data.arn}</Field>
                  <Field label="Resource ID">{data.resourceId}</Field>
                  <Field label="Account">{data.accountId}</Field>
                  <Field label="Region">{data.region}</Field>
                  <Field label="First seen">{formatDateTime(data.firstSeen)}</Field>
                  <Field label="Last seen">{formatDateTime(data.lastSeen)}</Field>
                  {data.deletedAt && <Field label="Deleted">{formatDateTime(data.deletedAt)}</Field>}
                </Table.Tbody>
              </Table>
            </Tabs.Panel>

            <Tabs.Panel value="related" pt="md">
              <RelatedList items={data.related} />
            </Tabs.Panel>

            <Tabs.Panel value="tags" pt="md">
              {Object.keys(data.tags).length === 0 ? (
                <Text size="sm" c="dimmed">
                  No tags.
                </Text>
              ) : (
                <Table>
                  <Table.Tbody>
                    {Object.entries(data.tags)
                      .sort(([a], [b]) => a.localeCompare(b))
                      .map(([k, v]) => (
                        <Field key={k} label={k}>
                          {v}
                        </Field>
                      ))}
                  </Table.Tbody>
                </Table>
              )}
            </Tabs.Panel>

            <Tabs.Panel value="raw" pt="md">
              <Code block>{JSON.stringify(data.data, null, 2)}</Code>
            </Tabs.Panel>
          </Tabs>
        </Stack>
      )}
    </Drawer>
  )
}
