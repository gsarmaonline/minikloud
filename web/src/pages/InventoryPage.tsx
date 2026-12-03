import {
  Alert,
  Card,
  Group,
  Loader,
  MultiSelect,
  Pagination,
  ScrollArea,
  SimpleGrid,
  Stack,
  Switch,
  Table,
  Text,
  TextInput,
  Title,
  UnstyledButton,
} from '@mantine/core'
import { useDebouncedValue } from '@mantine/hooks'
import { IconSearch } from '@tabler/icons-react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useState } from 'react'

import { fetchResources, fetchStats, type ResourceFilter } from '../api'
import { StateBadge, TypeLabel } from '../components/TypeBadge'
import { useDetail } from '../detail'
import { formatRelative } from '../format'
import { metaFor, services } from '../inventoryTypes'

const PAGE_SIZE = 50

export function InventoryPage() {
  const [regions, setRegions] = useState<string[]>([])
  const [types, setTypes] = useState<string[]>([])
  const [search, setSearch] = useState('')
  const [deleted, setDeleted] = useState(false)
  const [page, setPage] = useState(1)
  const [q] = useDebouncedValue(search, 300)
  const openDetail = useDetail((s) => s.open)

  const filter: ResourceFilter = { regions, types, q, deleted }
  const stats = useQuery({ queryKey: ['stats'], queryFn: fetchStats })
  const resources = useQuery({
    queryKey: ['resources', filter, page],
    queryFn: () => fetchResources(filter, PAGE_SIZE, (page - 1) * PAGE_SIZE),
    placeholderData: keepPreviousData,
  })

  // Any filter change goes back to the first page.
  const withReset =
    <T,>(set: (v: T) => void) =>
    (v: T) => {
      set(v)
      setPage(1)
    }

  const serviceCounts = services.map((s) => ({
    ...s,
    types: stats.data?.byType.filter((c) => c.key.startsWith(`${s.key}:`)) ?? [],
  }))

  const total = resources.data?.total ?? 0

  return (
    <Stack p="md" gap="md">
      <Group justify="space-between">
        <Title order={3}>Inventory</Title>
        <Text c="dimmed" size="sm">
          {stats.data?.total ?? 0} live resources
        </Text>
      </Group>

      <SimpleGrid cols={{ base: 2, sm: 3, lg: 5 }}>
        {serviceCounts.map((s) => {
          const count = s.types.reduce((n, c) => n + c.count, 0)
          const keys = s.types.map((c) => c.key)
          const active = keys.length > 0 && keys.every((k) => types.includes(k)) && types.length === keys.length
          return (
            <UnstyledButton key={s.key} onClick={() => withReset(setTypes)(active ? [] : keys)}>
              <Card withBorder padding="sm" bg={active ? 'var(--mantine-primary-color-light)' : undefined}>
                <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
                  {s.label}
                </Text>
                <Text size="xl" fw={700}>
                  {count}
                </Text>
                <Text size="xs" c="dimmed" lineClamp={1}>
                  {s.types.map((c) => `${c.count} ${metaFor(c.key).label}`).join(' · ') || 'none'}
                </Text>
              </Card>
            </UnstyledButton>
          )
        })}
      </SimpleGrid>

      <Group align="flex-end">
        <TextInput
          label="Search"
          placeholder="Name, ID, ARN, or tag"
          leftSection={<IconSearch size={14} />}
          value={search}
          onChange={(e) => {
            setSearch(e.currentTarget.value)
            setPage(1)
          }}
          w={260}
        />
        <MultiSelect
          label="Region"
          placeholder={regions.length ? undefined : 'All regions'}
          data={stats.data?.byRegion.map((c) => ({ value: c.key, label: `${c.key} (${c.count})` })) ?? []}
          value={regions}
          onChange={withReset(setRegions)}
          searchable
          clearable
          w={260}
        />
        <MultiSelect
          label="Type"
          placeholder={types.length ? undefined : 'All types'}
          data={stats.data?.byType.map((c) => ({ value: c.key, label: `${metaFor(c.key).label} (${c.count})` })) ?? []}
          value={types}
          onChange={withReset(setTypes)}
          searchable
          clearable
          w={300}
        />
        <Switch
          label="Show deleted"
          checked={deleted}
          onChange={(e) => withReset(setDeleted)(e.currentTarget.checked)}
          mb={8}
        />
      </Group>

      {resources.error && <Alert color="red">{resources.error.message}</Alert>}

      <Card withBorder padding={0}>
        <ScrollArea>
          <Table highlightOnHover striped verticalSpacing="xs" miw={900}>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Type</Table.Th>
                <Table.Th>Region</Table.Th>
                <Table.Th>State</Table.Th>
                <Table.Th>Resource ID</Table.Th>
                <Table.Th>Last seen</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {resources.data?.items.map((r) => (
                <Table.Tr key={r.arn} style={{ cursor: 'pointer' }} onClick={() => openDetail(r.arn)}>
                  <Table.Td fw={500}>{r.name}</Table.Td>
                  <Table.Td>
                    <TypeLabel type={r.type} />
                  </Table.Td>
                  <Table.Td>{r.region}</Table.Td>
                  <Table.Td>
                    <StateBadge state={r.state} deleted={!!r.deletedAt} />
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" ff="monospace">
                      {r.resourceId}
                    </Text>
                  </Table.Td>
                  <Table.Td>{formatRelative(r.lastSeen)}</Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </ScrollArea>
        {resources.isPending && (
          <Group justify="center" p="md">
            <Loader size="sm" />
          </Group>
        )}
        {resources.data && total === 0 && (
          <Text c="dimmed" ta="center" p="lg">
            No resources match. If you have not scanned yet, use Scan now in the header.
          </Text>
        )}
      </Card>

      {total > PAGE_SIZE && (
        <Group justify="space-between">
          <Text size="sm" c="dimmed">
            {(page - 1) * PAGE_SIZE + 1}–{Math.min(page * PAGE_SIZE, total)} of {total}
          </Text>
          <Pagination total={Math.ceil(total / PAGE_SIZE)} value={page} onChange={setPage} />
        </Group>
      )}
    </Stack>
  )
}
