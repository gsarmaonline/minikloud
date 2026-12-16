import { ImportedSection } from '../components/imports/ImportedSection'
import {
  ActionIcon,
  Alert,
  Badge,
  Button,
  Card,
  Code,
  Group,
  Modal,
  PasswordInput,
  SegmentedControl,
  Select,
  Stack,
  Table,
  Text,
  TextInput,
  Title,
} from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { notifications } from '@mantine/notifications'
import { IconCopy, IconPlus, IconTrash } from '@tabler/icons-react'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'

import type { SecretStore } from '../api'
import { useDeleteSecret, useOpenBao, usePutSecret, useSecrets, useSecretStore, useSetSecretStore } from '../secrets'

const titles = { builtin: 'Built in', openbao: 'OpenBao', 'openbao-cluster': 'OpenBao on a cluster' } as const

function WhereSecretsLive({ current }: { current: SecretStore }) {
  const save = useSetSecretStore()
  const [kind, setKind] = useState<string>(current.kind)
  const [address, setAddress] = useState(current.address ?? '')
  const [mount, setMount] = useState(current.mount || 'secret')
  const [token, setToken] = useState('')
  const [clusterId, setClusterId] = useState<string | null>(current.cluster_id ? String(current.cluster_id) : null)
  const onCluster = kind === 'openbao-cluster'
  const baos = useOpenBao(onCluster)
  const chosen = baos.data?.find((b) => String(b.cluster_id) === clusterId)
  useEffect(() => {
    setKind(current.kind)
    setAddress(current.address ?? '')
    setMount(current.mount || 'secret')
    setClusterId(current.cluster_id ? String(current.cluster_id) : null)
  }, [current.kind, current.address, current.mount, current.cluster_id])

  const bao = kind === 'openbao'
  const changed = kind !== current.kind || (onCluster && clusterId !== (current.cluster_id ? String(current.cluster_id) : null)) || (bao && (address !== (current.address ?? '') || mount !== (current.mount || 'secret') || token !== ''))
  const ready = onCluster ? clusterId !== null && chosen?.installed === true : !bao || (address.trim() !== '' && (token !== '' || (current.kind === 'openbao' && current.has_token)))

  return (
    <Card withBorder padding="lg">
      <Group justify="space-between" mb="xs">
        <div>
          <Title order={4}>Secret manager</Title>
          <Text size="sm" c="dimmed">
            Where the secrets that apps refer to are kept. Pick one; apps do not change.
          </Text>
        </div>
        <Badge variant="light" color={current.error ? 'red' : 'green'}>
          {current.error ? 'not working' : `using ${titles[current.kind]}`}
        </Badge>
      </Group>
      {current.error && (
        <Alert color="red" mb="sm">
          {current.error}
        </Alert>
      )}
      <Stack>
        <SegmentedControl
          value={kind}
          onChange={setKind}
          data={[
            { value: 'builtin', label: 'Built in' },
            { value: 'openbao-cluster', label: 'OpenBao on a cluster' },
            { value: 'openbao', label: 'OpenBao elsewhere' },
          ]}
          w="fit-content"
        />
        {onCluster ? (
          <>
            <Text size="sm">
              minikloud installs OpenBao on one of your clusters, sets it up and unseals it, so there is nothing to run
              yourself. Apps on every cluster can use it. It is reached through the cluster and is not exposed.
            </Text>
            <Select
              label="Cluster"
              placeholder={baos.isPending ? 'Looking…' : 'Choose a cluster'}
              data={(baos.data ?? []).map((b) => ({ value: String(b.cluster_id), label: b.cluster_name }))}
              value={clusterId}
              onChange={setClusterId}
              allowDeselect={false}
            />
            {chosen && !chosen.installed && (
              <Alert color="yellow">
                OpenBao is not on {chosen.cluster_name} yet. Turn it on in that cluster&apos;s{' '}
                <Text component={Link} to={`/clusters/${chosen.cluster_id}`} inherit c="blue">
                  platform settings
                </Text>{' '}
                and apply the platform, then come back.
              </Alert>
            )}
            {chosen?.installed && (
              <Text size="sm" c={chosen.ready ? 'green' : 'dimmed'}>
                {chosen.error
                  ? chosen.error
                  : !chosen.running
                    ? 'OpenBao is starting.'
                    : chosen.ready
                      ? 'OpenBao is set up and unsealed.'
                      : chosen.sealed
                        ? 'OpenBao is sealed. Saving unseals it.'
                        : 'OpenBao is running and needs setting up. Saving does it.'}
              </Text>
            )}
            <Text size="xs" c="dimmed">
              minikloud keeps OpenBao&apos;s unseal key and root token sealed in its own database, and unseals OpenBao
              again after every restart. Removing the add-on deletes its secrets.
            </Text>
          </>
        ) : bao ? (
          <>
            <Text size="sm">
              OpenBao (or Vault) with a KV version 2 engine. Give minikloud a token whose policy lets it read and write
              secrets in that engine. The token is tried now, then stored sealed.
            </Text>
            <Group grow align="flex-start">
              <TextInput label="Address" placeholder="https://bao.example.com:8200" value={address} onChange={(e) => setAddress(e.currentTarget.value)} />
              <TextInput label="KV engine" description="The mount path" value={mount} onChange={(e) => setMount(e.currentTarget.value)} />
            </Group>
            <PasswordInput
              label="Token"
              placeholder={current.kind === 'openbao' && current.has_token ? 'Saved. Leave empty to keep it.' : ''}
              value={token}
              onChange={(e) => setToken(e.currentTarget.value)}
            />
          </>
        ) : (
          <Text size="sm">
            Secrets are kept in minikloud&apos;s own database, sealed with its key. Nothing else to run.
          </Text>
        )}
        {kind !== current.kind && (
          <Text size="xs" c="dimmed">
            Secrets already in the {titles[current.kind]} store are not copied. Add them to the new one before the next deploy.
          </Text>
        )}
        <Group justify="flex-end">
          <Button
            loading={save.isPending}
            disabled={!changed || !ready}
            onClick={() =>
              save.mutate(
                { kind, address: address.trim(), mount: mount.trim(), token, cluster_id: clusterId ? Number(clusterId) : undefined },
                {
                  onSuccess: () => {
                    setToken('')
                    notifications.show({ color: 'green', message: 'Secret manager saved.' })
                  },
                },
              )
            }
          >
            {onCluster ? 'Set up and use' : bao ? 'Test and save' : 'Save'}
          </Button>
        </Group>
      </Stack>
    </Card>
  )
}

function AddSecret({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const put = usePutSecret()
  const [name, setName] = useState('')
  const [value, setValue] = useState('')
  const valid = /^[A-Za-z0-9][A-Za-z0-9._-]*(\/[A-Za-z0-9][A-Za-z0-9._-]*)*$/.test(name)
  const close = () => {
    setName('')
    setValue('')
    onClose()
  }
  return (
    <Modal opened={opened} onClose={close} title="Add a secret">
      <Stack>
        <TextInput
          label="Name"
          description="Use / to group them, such as prod/db-password"
          value={name}
          onChange={(e) => setName(e.currentTarget.value)}
          error={name !== '' && !valid ? 'Letters, digits, . _ - and / between parts' : undefined}
        />
        <PasswordInput label="Value" value={value} onChange={(e) => setValue(e.currentTarget.value)} />
        <Text size="xs" c="dimmed">
          The value is never shown again. Saving a name that exists replaces it.
        </Text>
        <Group justify="flex-end">
          <Button
            disabled={!valid || value === ''}
            loading={put.isPending}
            onClick={() => put.mutate({ name, value }, { onSuccess: close })}
          >
            Save secret
          </Button>
        </Group>
      </Stack>
    </Modal>
  )
}

export function SecretsPage() {
  const store = useSecretStore()
  const secrets = useSecrets()
  const del = useDeleteSecret()
  const [opened, modal] = useDisclosure(false)
  const names = secrets.data?.secrets ?? []

  return (
    <Stack>
      <Group justify="space-between">
        <div>
          <Title order={2}>Secrets</Title>
          <Text c="dimmed">
            Keep passwords and keys here and point an app at them, so they are not written into its spec.
          </Text>
        </div>
        <Button leftSection={<IconPlus size={16} />} onClick={modal.open}>
          Add secret
        </Button>
      </Group>

      {store.data && <WhereSecretsLive current={store.data} />}

      <Card withBorder padding={0}>
        <Group justify="space-between" p="lg" pb="sm">
          <Title order={4}>Secrets{store.data ? ` in ${titles[store.data.kind]}` : ''}</Title>
        </Group>
        {secrets.data?.error && (
          <Alert color="red" mx="lg" mb="md">
            {secrets.data.error}
          </Alert>
        )}
        {secrets.data && !secrets.data.error && names.length === 0 && (
          <Text c="dimmed" px="lg" pb="lg">
            No secrets yet.
          </Text>
        )}
        {names.length > 0 && (
          <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Use it in an app as</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {names.map((n) => (
                <Table.Tr key={n}>
                  <Table.Td>
                    <Text fw={600} size="sm">
                      {n}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Group gap="xs">
                      <Code>{`secret://${n}`}</Code>
                      <ActionIcon
                        variant="subtle"
                        size="sm"
                        aria-label={`Copy the reference to ${n}`}
                        onClick={() => {
                          void navigator.clipboard?.writeText(`secret://${n}`)
                          notifications.show({ message: 'Copied.' })
                        }}
                      >
                        <IconCopy size={14} />
                      </ActionIcon>
                    </Group>
                  </Table.Td>
                  <Table.Td ta="right">
                    <ActionIcon
                      variant="subtle"
                      color="red"
                      aria-label={`Delete ${n}`}
                      loading={del.isPending && del.variables === n}
                      onClick={() => {
                        if (window.confirm(`Delete the secret ${n}? Apps that refer to it fail to deploy until it is back.`)) del.mutate(n)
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
      </Card>

      <Card withBorder padding="lg">
        <Title order={5}>Using a secret</Title>
        <Text size="sm" c="dimmed" mt={4}>
          In the app&apos;s spec, give a secret a reference instead of a value. minikloud reads it when the app deploys,
          so changing it here reaches the app on its next deploy.
        </Text>
        <Code block mt="sm">{`secrets:
  DB_PASSWORD: secret://prod/db-password
  API_KEY: secret://prod/stripe#key   # a field other than "value"`}</Code>
      </Card>
      <ImportedSection kind="secret" />

      <AddSecret opened={opened} onClose={modal.close} />
    </Stack>
  )
}
