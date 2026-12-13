import { ActionIcon, Alert, Badge, Button, Card, Code, CopyButton, Group, Modal, PasswordInput, Stack, Table, Text, TextInput, Title } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { IconPlus, IconTrash } from '@tabler/icons-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { GitSyncCard } from '../components/GitSyncCard'
import { MetricsCard } from '../components/MetricsCard'
import { AddAccount } from '../components/clusters/CloudServersModal'
import { useApiTokens, useCloudAccounts, useCreateApiToken, useDeleteApiToken, useDeleteCloudAccount, useSetTailscaleKey, useTailscale } from '../clusters'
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

function ApiTokensCard() {
  const tokens = useApiTokens()
  const create = useCreateApiToken()
  const remove = useDeleteApiToken()
  const [name, setName] = useState('')
  const [made, setMade] = useState<string | null>(null)
  const list = tokens.data ?? []

  return (
    <Card withBorder padding={0}>
      <Stack p="lg" pb="sm" gap="xs">
        <div>
          <Title order={4}>API tokens</Title>
          <Text size="sm" c="dimmed">
            For the <Code>mk</Code> command line and for CI: a token does what you can do here. <Code>mk login</Code>{' '}
            makes one for you; make one for a CI job and give it to the job as <Code>MK_TOKEN</Code>. A token is shown
            once, when it is made.
          </Text>
        </div>
        {made && (
          <Alert color="green" title="Copy the token now; it is not shown again" withCloseButton onClose={() => setMade(null)}>
            <Group wrap="nowrap">
              <Code style={{ flex: 1, wordBreak: 'break-all' }}>{made}</Code>
              <CopyButton value={made}>
                {({ copied, copy }) => (
                  <Button size="xs" variant="default" onClick={copy}>
                    {copied ? 'Copied' : 'Copy'}
                  </Button>
                )}
              </CopyButton>
            </Group>
          </Alert>
        )}
        <Group align="flex-end">
          <TextInput
            style={{ flex: 1 }}
            label="New token"
            placeholder="a name, such as github-actions"
            maxLength={100}
            value={name}
            onChange={(e) => setName(e.currentTarget.value)}
          />
          <Button
            disabled={name.trim() === ''}
            loading={create.isPending}
            onClick={() =>
              create.mutate(name.trim(), {
                onSuccess: (t) => {
                  setName('')
                  setMade(t.token ?? null)
                },
              })
            }
          >
            Make token
          </Button>
        </Group>
      </Stack>
      {tokens.isError && <Alert color="red" m="lg">{tokens.error.message}</Alert>}
      {list.length > 0 && (
        <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Name</Table.Th>
              <Table.Th>Made</Table.Th>
              <Table.Th>Last used</Table.Th>
              <Table.Th />
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {list.map((t) => (
              <Table.Tr key={t.id}>
                <Table.Td>
                  <Text fw={600} size="sm">
                    {t.name}
                  </Text>
                </Table.Td>
                <Table.Td>
                  <Text size="sm" c="dimmed">
                    {formatRelative(t.created_at)}
                  </Text>
                </Table.Td>
                <Table.Td>
                  <Text size="sm" c="dimmed">
                    {formatRelative(t.last_used_at)}
                  </Text>
                </Table.Td>
                <Table.Td ta="right">
                  <ActionIcon
                    variant="subtle"
                    color="red"
                    aria-label={`Revoke ${t.name}`}
                    loading={remove.isPending && remove.variables === t.id}
                    onClick={() => {
                      if (window.confirm(`Revoke the token ${t.name}? Whatever uses it stops working at once.`)) remove.mutate(t.id)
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
      {tokens.data && list.length === 0 && (
        <Text c="dimmed" p="lg" pt={0}>
          No tokens yet.
        </Text>
      )}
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
      <ApiTokensCard />
      <CloudAccounts />
      <TailscaleCard />
      <MetricsCard />
      <GitSyncCard />
    </Stack>
  )
}
