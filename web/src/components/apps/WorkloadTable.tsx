import { Badge, Table, Text } from '@mantine/core'

import type { Workload } from '../../api'
import { formatRelative } from '../../format'

export function workloadBadge(w: Workload) {
  if (w.kind === 'CronJob') {
    return (
      <Badge color="gray" variant="light">
        scheduled
      </Badge>
    )
  }
  const ok = w.ready >= w.desired
  return (
    <Badge color={ok ? 'green' : w.ready > 0 ? 'yellow' : 'red'} variant="light">
      {w.ready}/{w.desired} ready
    </Badge>
  )
}

export function WorkloadTable({ workloads }: { workloads: Workload[] }) {
  return (
    <Table.ScrollContainer minWidth={520}>
      <Table verticalSpacing="sm" horizontalSpacing="md">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Kind</Table.Th>
            <Table.Th>State</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {workloads.map((w) => (
            <Table.Tr key={`${w.namespace}/${w.kind}/${w.name}`}>
              <Table.Td>
                <Text size="sm" fw={500}>
                  {w.name}
                </Text>
              </Table.Td>
              <Table.Td>
                <Text size="sm" c="dimmed">
                  {w.kind}
                </Text>
              </Table.Td>
              <Table.Td>
                {workloadBadge(w)}
                {w.kind === 'CronJob' && (
                  <Text size="xs" c="dimmed" mt={2}>
                    <Text span ff="monospace" size="xs">
                      {w.schedule}
                    </Text>
                    {' · '}last run {w.last_run ? formatRelative(w.last_run) : 'never'}
                  </Text>
                )}
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  )
}
