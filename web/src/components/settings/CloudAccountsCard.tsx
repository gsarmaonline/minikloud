import { ActionIcon, Alert, Badge, Button, Card, Group, Modal, Switch, Table, Text, Title } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { IconPlus, IconTrash } from '@tabler/icons-react'

import { useCloudAccounts, useDeleteCloudAccount, useSetCloudAccountReadOnly } from '../../clusters'
import { formatRelative } from '../../format'
import { AddAccount } from '../clusters/CloudServersModal'

const providers: Record<string, string> = { hetzner: 'Hetzner Cloud', aws: 'AWS' }

export function CloudAccountsCard() {
  const accounts = useCloudAccounts()
  const remove = useDeleteCloudAccount()
  const setReadOnly = useSetCloudAccountReadOnly()
  const [opened, modal] = useDisclosure(false)
  const list = accounts.data ?? []

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="lg" pb="sm">
        <div>
          <Title order={4}>Cloud accounts</Title>
          <Text size="sm" c="dimmed">
            Credentials minikloud uses to create servers, databases, buckets and DNS records at a provider. They are
            stored sealed and never shown again. With a read-only account minikloud creates, changes and deletes nothing
            at the provider, whatever the credentials allow.
          </Text>
        </div>
        <Button leftSection={<IconPlus size={16} />} onClick={modal.open}>
          Add account
        </Button>
      </Group>
      {accounts.isError && <Alert color="red" m="lg">{accounts.error.message}</Alert>}
      {accounts.data && list.length === 0 && (
        <Text c="dimmed" p="lg" pt={0}>
          No accounts yet. Add one to create cloud servers from a cluster, or to give an app a managed database.
        </Text>
      )}
      {list.length > 0 && (
        <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Name</Table.Th>
              <Table.Th>Provider</Table.Th>
              <Table.Th>Read-only</Table.Th>
              <Table.Th>Added</Table.Th>
              <Table.Th />
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {list.map((a) => (
              <Table.Tr key={a.id}>
                <Table.Td>
                  <Text fw={600} size="sm">
                    {a.name}
                  </Text>
                </Table.Td>
                <Table.Td>
                  <Badge variant="light">{providers[a.provider] ?? a.provider}</Badge>
                </Table.Td>
                <Table.Td>
                  <Switch
                    checked={a.read_only}
                    aria-label={`Read-only for ${a.name}`}
                    disabled={setReadOnly.isPending && setReadOnly.variables?.id === a.id}
                    onChange={(e) => {
                      if (e.currentTarget.checked) return setReadOnly.mutate({ id: a.id, readOnly: true })
                      if (window.confirm(`Turn off read-only for ${a.name}? minikloud will be able to create, change and delete servers and resources in this account.`))
                        setReadOnly.mutate({ id: a.id, readOnly: false, confirm: a.name })
                    }}
                  />
                </Table.Td>
                <Table.Td>
                  <Text size="sm" c="dimmed">
                    {formatRelative(a.created_at)}
                  </Text>
                </Table.Td>
                <Table.Td ta="right">
                  <ActionIcon
                    variant="subtle"
                    color="red"
                    aria-label={`Remove ${a.name}`}
                    loading={remove.isPending && remove.variables === a.id}
                    onClick={() => {
                      if (window.confirm(`Remove the account ${a.name}? Servers and resources made with it stay where they are, but minikloud can no longer change them.`))
                        remove.mutate(a.id)
                    }}
                  >
                    <IconTrash size={16} />
                  </ActionIcon>
                </Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      )}
      <Modal opened={opened} onClose={modal.close} title="Add a cloud account" size="lg">
        <AddAccount offerReadOnly onDone={modal.close} />
      </Modal>
    </Card>
  )
}
