import { Alert, Button, Group, Modal, NumberInput, PasswordInput, Select, Stack, Text, TextInput } from '@mantine/core'
import { useState } from 'react'

import type { Job } from '../../api'
import { useCloudAccounts, useCloudOptions, useCreateCloudAccount, useProvision } from '../../clusters'

function AddAccount({ onDone }: { onDone: (id: number) => void }) {
  const create = useCreateCloudAccount()
  const [name, setName] = useState('hetzner')
  const [token, setToken] = useState('')
  return (
    <Stack>
      <Text size="sm">
        minikloud creates servers with a Hetzner Cloud API token. Make one in a project of its own (Security → API
        tokens, read &amp; write), so the servers and their bill are easy to tell apart.
      </Text>
      <TextInput label="Name" value={name} onChange={(e) => setName(e.currentTarget.value)} />
      <PasswordInput label="API token" value={token} onChange={(e) => setToken(e.currentTarget.value)} />
      <Text size="xs" c="dimmed">
        The token is tried against Hetzner, then stored sealed. It is never shown again.
      </Text>
      <Group justify="flex-end">
        <Button
          loading={create.isPending}
          disabled={name.trim() === '' || token.trim() === ''}
          onClick={() =>
            create.mutate({ name: name.trim(), provider: 'hetzner', token: token.trim() }, { onSuccess: (a) => onDone(a.id) })
          }
        >
          Save account
        </Button>
      </Group>
    </Stack>
  )
}

export function CloudServersModal({
  clusterId,
  clusterName,
  hasServer,
  opened,
  onClose,
  onStarted,
}: {
  clusterId: number
  clusterName: string
  hasServer: boolean
  opened: boolean
  onClose: () => void
  onStarted: (job: Job) => void
}) {
  const accounts = useCloudAccounts()
  const [picked, setPicked] = useState<string | null>(null)
  const accountId = picked ?? (accounts.data?.length === 1 ? String(accounts.data[0].id) : null)
  const options = useCloudOptions(accountId === null ? null : Number(accountId))
  const provision = useProvision(clusterId)
  const [location, setLocation] = useState<string | null>(null)
  const [size, setSize] = useState<string | null>(null)
  const [count, setCount] = useState<number | string>(1)

  const sizeInfo = options.data?.sizes.find((s) => s.name === size)
  const n = typeof count === 'number' ? count : 0
  const monthly = sizeInfo?.monthly_eur ? (Number(sizeInfo.monthly_eur) * n).toFixed(2) : null
  const noAccounts = accounts.data !== undefined && accounts.data.length === 0

  return (
    <Modal opened={opened} onClose={onClose} title={`Create servers for ${clusterName}`} size="lg">
      {accounts.isPending ? null : noAccounts ? (
        <AddAccount onDone={(id) => setPicked(String(id))} />
      ) : (
        <Stack>
          <Select
            label="Account"
            data={(accounts.data ?? []).map((a) => ({ value: String(a.id), label: `${a.name} (${a.provider})` }))}
            value={accountId}
            onChange={(v) => {
              setPicked(v)
              setLocation(null)
              setSize(null)
            }}
          />
          {options.isError && <Alert color="red">{options.error.message}</Alert>}
          <Group grow align="flex-start">
            <Select
              label="Location"
              placeholder={options.isPending && accountId ? 'Loading…' : 'Choose'}
              data={(options.data?.locations ?? []).map((l) => ({ value: l.name, label: `${l.name} — ${l.description}` }))}
              value={location}
              onChange={setLocation}
              disabled={!options.data}
            />
            <Select
              label="Size"
              placeholder={options.isPending && accountId ? 'Loading…' : 'Choose'}
              data={(options.data?.sizes ?? []).map((s) => ({
                value: s.name,
                label: `${s.name} — ${s.cpus} CPU, ${s.memory_gb} GB, ${s.disk_gb} GB disk${s.monthly_eur ? `, €${s.monthly_eur}/mo` : ''}`,
              }))}
              value={size}
              onChange={setSize}
              disabled={!options.data}
            />
          </Group>
          <NumberInput label="How many" min={1} max={5} value={count} onChange={setCount} w={140} allowDecimal={false} />
          <Text size="sm" c="dimmed">
            {hasServer
              ? 'The new servers join this cluster as agents.'
              : 'The first server becomes the cluster’s k3s server; the others join it as agents.'}{' '}
            Each is created with Ubuntu 24.04, reached over SSH with minikloud&apos;s key, and given a firewall that
            opens only SSH, 80 and 443 to the internet; k3s&apos;s own ports are open between the cluster&apos;s servers
            only.
          </Text>
          {monthly && (
            <Alert color="yellow" title="This costs money">
              {n} × {size} is about €{monthly} a month, billed by Hetzner from the moment the servers are created, until
              you destroy them.
            </Alert>
          )}
          <Group justify="flex-end">
            <Button variant="default" onClick={onClose}>
              Cancel
            </Button>
            <Button
              loading={provision.isPending}
              disabled={!accountId || !location || !size || n < 1 || n > 5}
              onClick={() =>
                provision.mutate(
                  { account_id: Number(accountId), count: n, size: size!, location: location! },
                  {
                    onSuccess: (job) => {
                      onClose()
                      onStarted(job)
                    },
                  },
                )
              }
            >
              Create {n} {n === 1 ? 'server' : 'servers'}
            </Button>
          </Group>
        </Stack>
      )}
    </Modal>
  )
}
