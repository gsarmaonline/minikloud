import { ActionIcon, Badge, Button, Group, Table, Text, Tooltip } from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconDownload, IconTrash } from '@tabler/icons-react'

import { api, type AppResource } from '../../api'
import { useDestroyResource } from '../../apps'

const STATUS: Record<AppResource['status'], { color: string; label: string }> = {
  applied: { color: 'green', label: 'As asked' },
  drifted: { color: 'orange', label: 'Drifted' },
  failed: { color: 'red', label: 'Failed' },
  detached: { color: 'gray', label: 'Kept, not in a spec' },
}

/**
 * Resources as a table. A resource that is kept, with no spec asking for it,
 * can be destroyed from here, by confirming its name.
 */
export function ResourcesList({ resources, showApp }: { resources: AppResource[]; showApp?: boolean }) {
  const destroy = useDestroyResource()
  const confirmDestroy = (r: AppResource) =>
    modals.openConfirmModal({
      title: `Destroy ${r.app}/${r.name}?`,
      children: (
        <Text size="sm">
          This destroys the {r.kind} in the cloud account {r.account}
          {r.data_bearing ? ', and the data in it. The data cannot be recovered' : ''}. Its Terraform state is deleted.
        </Text>
      ),
      labels: { confirm: 'Destroy', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => destroy.mutate({ app: r.app, name: r.name }),
    })

  return (
    <Table>
      <Table.Thead>
        <Table.Tr>
          {showApp && <Table.Th>App</Table.Th>}
          <Table.Th>Resource</Table.Th>
          <Table.Th>Made by</Table.Th>
          <Table.Th>Status</Table.Th>
          <Table.Th />
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {resources.map((r) => {
          const st = STATUS[r.status]
          return (
            <Table.Tr key={`${r.app}/${r.name}`}>
              {showApp && <Table.Td>{r.app}</Table.Td>}
              <Table.Td>
                <Text fw={500}>{r.name}</Text>
                <Text size="xs" c="dimmed">
                  {r.kind}
                </Text>
              </Table.Td>
              <Table.Td>
                <Text size="sm">{r.module}</Text>
                <Text size="xs" c="dimmed">
                  {r.account}
                </Text>
              </Table.Td>
              <Table.Td>
                <Group gap={6}>
                  <Badge color={st.color} variant="light">
                    {st.label}
                  </Badge>
                  {r.state_locked && (
                    <Badge color="yellow" variant="outline">
                      locked
                    </Badge>
                  )}
                </Group>
                {r.message && (
                  <Text size="xs" c="dimmed" mt={4} maw={420}>
                    {r.message}
                  </Text>
                )}
              </Table.Td>
              <Table.Td>
                <Group gap={4} justify="flex-end" wrap="nowrap">
                  <Tooltip label="Terraform files: run it yourself against its state">
                    <ActionIcon variant="subtle" component="a" href={api.resourceExportUrl(r.app, r.name)} aria-label="Terraform files">
                      <IconDownload size={16} />
                    </ActionIcon>
                  </Tooltip>
                  {r.status === 'detached' && (
                    <Button size="compact-xs" color="red" variant="light" leftSection={<IconTrash size={14} />} onClick={() => confirmDestroy(r)}>
                      Destroy
                    </Button>
                  )}
                </Group>
              </Table.Td>
            </Table.Tr>
          )
        })}
      </Table.Tbody>
    </Table>
  )
}
