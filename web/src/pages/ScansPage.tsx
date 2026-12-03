import { Alert, Badge, Card, Code, Collapse, Group, Loader, Stack, Table, Text, Title } from '@mantine/core'
import { Fragment, useState } from 'react'

import { formatDateTime, formatDuration } from '../format'
import { scanStatusColor, useScans } from '../scans'

export function ScansPage() {
  const { data, isPending, error } = useScans()
  const [expanded, setExpanded] = useState<number | null>(null)

  return (
    <Stack p="md">
      <Title order={3}>Scans</Title>
      {error && <Alert color="red">{error.message}</Alert>}
      {isPending && <Loader size="sm" />}
      <Card withBorder padding={0}>
        <Table highlightOnHover verticalSpacing="xs">
          <Table.Thead>
            <Table.Tr>
              <Table.Th>#</Table.Th>
              <Table.Th>Status</Table.Th>
              <Table.Th>Trigger</Table.Th>
              <Table.Th>Started</Table.Th>
              <Table.Th>Duration</Table.Th>
              <Table.Th>Account</Table.Th>
              <Table.Th>Resources</Table.Th>
              <Table.Th>Errors</Table.Th>
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {data?.scans.map((s) => {
              const hasDetails = !!s.error || s.errors.length > 0
              const open = expanded === s.id
              return (
                <Fragment key={s.id}>
                  <Table.Tr
                    style={{ cursor: hasDetails ? 'pointer' : undefined }}
                    onClick={() => hasDetails && setExpanded(open ? null : s.id)}
                  >
                    <Table.Td>{s.id}</Table.Td>
                    <Table.Td>
                      <Badge color={scanStatusColor[s.status]} variant="light">
                        {s.status}
                      </Badge>
                    </Table.Td>
                    <Table.Td>{s.trigger}</Table.Td>
                    <Table.Td>{formatDateTime(s.startedAt)}</Table.Td>
                    <Table.Td>{formatDuration(s.startedAt, s.finishedAt)}</Table.Td>
                    <Table.Td>{s.accountId || '—'}</Table.Td>
                    <Table.Td>{s.status === 'running' ? '…' : s.resourceCount}</Table.Td>
                    <Table.Td>{s.error ? 1 : s.errors.length}</Table.Td>
                  </Table.Tr>
                  {hasDetails && (
                    <Table.Tr>
                      <Table.Td colSpan={8} p={0} style={{ borderTop: open ? undefined : 'none' }}>
                        <Collapse expanded={open}>
                          <Stack gap="xs" p="sm">
                            {s.error && <Alert color="red">{s.error}</Alert>}
                            {s.errors.map((e) => (
                              <Group key={`${e.collector}-${e.region}`} gap="xs" wrap="nowrap" align="flex-start">
                                <Badge variant="outline" miw={160}>
                                  {e.collector} · {e.region}
                                </Badge>
                                <Code style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{e.error}</Code>
                              </Group>
                            ))}
                          </Stack>
                        </Collapse>
                      </Table.Td>
                    </Table.Tr>
                  )}
                </Fragment>
              )
            })}
          </Table.Tbody>
        </Table>
        {data && data.scans.length === 0 && (
          <Text c="dimmed" ta="center" p="lg">
            No scans yet.
          </Text>
        )}
      </Card>
    </Stack>
  )
}
