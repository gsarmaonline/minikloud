import { ActionIcon, Alert, Badge, Button, Card, Group, Modal, PasswordInput, Stack, Table, Text, Title } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { IconPlus, IconTrash } from '@tabler/icons-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { GitSyncCard } from '../components/GitSyncCard'
import { MetricsCard } from '../components/MetricsCard'
import { AddAccount } from '../components/clusters/CloudServersModal'
import { useCloudAccounts, useDeleteCloudAccount, useSetTailscaleKey, useTailscale } from '../clusters'
import { formatRelative } from '../format'

const providers: Record<string, string> = { hetzner: 'Hetzner Cloud', aws: 'AWS' }

function CloudAccounts() {
  const accounts = useCloudAccounts()
  const remove = useDeleteCloudAccount()
  const [opened, modal] = useDisclosure(false)
  const list = accounts.data ?? []

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="lg" pb="sm">
        <div>
          <Title order={4}>Cloud accounts</Title>
          <Text size="sm" c="dimmed">
            Credentials minikloud uses to create servers, databases, buckets and DNS records at a provider. They are
            stored sealed and never shown again.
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
        <AddAccount onDone={modal.close} />
      </Modal>
    </Card>
  )
}

function TailscaleCard() {
  const status = useTailscale()
  const save = useSetTailscaleKey()
  const [key, setKey] = useState('')
  const configured = status.data?.configured

  return (
    <Card withBorder padding="lg">
      <Stack>
        <Group justify="space-between" align="flex-start">
          <div>
            <Title order={4}>Tailscale</Title>
            <Text size="sm" c="dimmed">
              The auth key new cloud servers join your tailnet with, when you choose that for a cluster. minikloud
              reaches such servers over the tailnet, so the machine it runs on must be on it too, and SSH is closed to
              the internet. Make a <b>reusable</b> and <b>ephemeral</b> key, tagged, with a short expiry (Tailscale admin
              console → Settings → Keys). It is stored sealed and never shown again.
            </Text>
          </div>
          {configured !== undefined && (
            <Badge color={configured ? 'green' : 'gray'} variant="light">
              {configured ? 'key saved' : 'no key'}
            </Badge>
          )}
        </Group>
        <Group align="flex-end">
          <PasswordInput
            style={{ flex: 1 }}
            label={configured ? 'Replace the auth key' : 'Auth key'}
            placeholder="tskey-auth-…"
            value={key}
            onChange={(e) => setKey(e.currentTarget.value)}
          />
          <Button
            disabled={key.trim() === ''}
            loading={save.isPending && save.variables !== null}
            onClick={() => save.mutate(key.trim(), { onSuccess: () => setKey('') })}
          >
            Save
          </Button>
          {configured && (
            <Button
              variant="default"
              color="red"
              loading={save.isPending && save.variables === null}
              onClick={() => {
                if (window.confirm('Remove the Tailscale auth key? Servers already on the tailnet stay there, but new ones cannot join it.')) save.mutate(null)
              }}
            >
              Remove
            </Button>
          )}
        </Group>
      </Stack>
    </Card>
  )
}

export function SettingsPage() {
  return (
    <Stack>
      <div>
        <Title order={2}>Settings</Title>
        <Text c="dimmed">
          Where minikloud gets its credentials, and where its configuration is kept. What a provider offers is on the{' '}
          <Text component={Link} to="/storage" inherit c="blue">
            Storage page
          </Text>
          .
        </Text>
      </div>
      <CloudAccounts />
      <TailscaleCard />
      <MetricsCard />
      <GitSyncCard />
    </Stack>
  )
}
