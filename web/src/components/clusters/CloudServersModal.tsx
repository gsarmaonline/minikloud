import { Alert, Button, Group, Modal, NumberInput, PasswordInput, SegmentedControl, Select, Stack, Switch, Text, TextInput } from '@mantine/core'
import { useState } from 'react'

import type { Job } from '../../api'
import { Link } from 'react-router'

import { useCloudAccounts, useCloudOptions, useCreateCloudAccount, useProvision, useTailscale } from '../../clusters'

/** offerReadOnly is off where the account is being added in order to create servers with it. */
export function AddAccount({ onDone, offerReadOnly = false }: { onDone: (id: number) => void; offerReadOnly?: boolean }) {
  const create = useCreateCloudAccount()
  const [readOnly, setReadOnly] = useState(false)
  const [provider, setProvider] = useState<string>('hetzner')
  const [name, setName] = useState('hetzner')
  const [token, setToken] = useState('')
  const [keyId, setKeyId] = useState('')
  const [secret, setSecret] = useState('')
  const aws = provider === 'aws'
  const credential = aws ? `${keyId.trim()}:${secret.trim()}` : token.trim()
  const ready = name.trim() !== '' && (aws ? keyId.trim() !== '' && secret.trim() !== '' : token.trim() !== '')
  return (
    <Stack>
      <SegmentedControl
        fullWidth
        data={[
          { value: 'hetzner', label: 'Hetzner Cloud' },
          { value: 'aws', label: 'AWS (EC2)' },
        ]}
        value={provider}
        onChange={(v) => {
          setProvider(v)
          setName(v)
        }}
      />
      {aws ? (
        <Text size="sm">
          Use the access key of an IAM user made for minikloud, with permission to use EC2 (run, describe and terminate
          instances, and manage security groups) in the regions you will use. Servers are created in each region&apos;s
          default VPC.
        </Text>
      ) : (
        <Text size="sm">
          minikloud creates servers with a Hetzner Cloud API token. Make one in a project of its own (Security → API
          tokens, read &amp; write), so the servers and their bill are easy to tell apart.
        </Text>
      )}
      <TextInput label="Name" value={name} onChange={(e) => setName(e.currentTarget.value)} />
      {aws ? (
        <>
          <TextInput label="Access key id" placeholder="AKIA…" value={keyId} onChange={(e) => setKeyId(e.currentTarget.value)} />
          <PasswordInput label="Secret access key" value={secret} onChange={(e) => setSecret(e.currentTarget.value)} />
        </>
      ) : (
        <PasswordInput label="API token" value={token} onChange={(e) => setToken(e.currentTarget.value)} />
      )}
      {offerReadOnly && (
        <Switch
          label="Read-only"
          description="minikloud will not create, change or delete anything in this account, even if the credentials allow it. You can change this later."
          checked={readOnly}
          onChange={(e) => setReadOnly(e.currentTarget.checked)}
        />
      )}
      <Text size="xs" c="dimmed">
        The credentials are tried against the provider, then stored sealed. They are never shown again.
      </Text>
      <Group justify="flex-end">
        <Button
          loading={create.isPending}
          disabled={!ready}
          onClick={() => create.mutate({ name: name.trim(), provider, token: credential, read_only: readOnly }, { onSuccess: (a) => onDone(a.id) })}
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
  tailscale,
  opened,
  onClose,
  onStarted,
}: {
  clusterId: number
  clusterName: string
  hasServer: boolean
  /** The cluster's servers are on the tailnet already. */
  tailscale?: boolean
  opened: boolean
  onClose: () => void
  onStarted: (job: Job) => void
}) {
  const accounts = useCloudAccounts()
  const [picked, setPicked] = useState<string | null>(null)
  const writable = (accounts.data ?? []).filter((a) => !a.read_only)
  const accountId = picked ?? (writable.length === 1 ? String(writable[0].id) : null)
  const options = useCloudOptions(accountId === null ? null : Number(accountId))
  const provision = useProvision(clusterId)
  const [location, setLocation] = useState<string | null>(null)
  const [size, setSize] = useState<string | null>(null)
  const [count, setCount] = useState<number | string>(1)
  const [tailnet, setTailnet] = useState(false)
  const ts = useTailscale()

  const sizeInfo = options.data?.sizes.find((s) => s.name === size)
  const n = typeof count === 'number' ? count : 0
  const monthly = sizeInfo?.monthly_eur ? (Number(sizeInfo.monthly_eur) * n).toFixed(2) : null
  const noAccounts = accounts.data !== undefined && accounts.data.length === 0
  const provider = accounts.data?.find((a) => String(a.id) === accountId)?.provider
  const place = provider === 'aws' ? 'Region' : 'Location'

  return (
    <Modal opened={opened} onClose={onClose} title={`Create servers for ${clusterName}`} size="lg">
      {accounts.isPending ? null : noAccounts ? (
        <AddAccount onDone={(id) => setPicked(String(id))} />
      ) : (
        <Stack>
          <Select
            label="Account"
            data={(accounts.data ?? []).map((a) => ({
              value: String(a.id),
              label: `${a.name} (${a.provider})${a.read_only ? ', read-only' : ''}`,
              disabled: a.read_only,
            }))}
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
              label={place}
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
          {provider === 'hetzner' && (tailscale || !hasServer) && (
            <Stack gap={4}>
              <Switch
                label="Put the servers on my Tailscale tailnet"
                checked={tailscale || tailnet}
                disabled={tailscale}
                onChange={(e) => setTailnet(e.currentTarget.checked)}
              />
              <Text size="xs" c="dimmed">
                minikloud reaches the servers over the tailnet, they reach each other there, and SSH is closed to the
                internet; only 80 and 443 stay open for your apps. The server minikloud runs on must be on the same
                tailnet (<code>install.sh install --tailscale-join KEY</code>), and an auth key must be saved in{' '}
                <Text component={Link} to="/settings/tailscale" inherit c="blue">
                  Settings → Tailscale
                </Text>
                . This is chosen with a cluster&apos;s first servers.
              </Text>
              {(tailscale || tailnet) && ts.data && !ts.data.configured && (
                <Alert color="orange">
                  No Tailscale auth key is saved yet. Save one in Settings first.
                </Alert>
              )}
            </Stack>
          )}
          <Text size="sm" c="dimmed">
            {hasServer
              ? 'The new servers join this cluster as agents.'
              : 'The first server becomes the cluster’s k3s server; the others join it as agents.'}{' '}
            Each is created with Ubuntu 24.04, reached over SSH with minikloud&apos;s key, and given a firewall that
            opens only SSH, 80 and 443 to the internet; k3s&apos;s own ports are open between the cluster&apos;s servers
            only (on the tailnet: only 80 and 443).{provider === 'aws' && ' On AWS, each gets a 40 GB disk, and a public IPv4 address that AWS bills hourly.'}
          </Text>
          {size && (
            <Alert color="yellow" title="This costs money">
              {monthly
                ? `${n} × ${size} is about €${monthly} a month, billed from the moment the servers are created, until you destroy them.`
                : `${n} × ${size} is billed by the hour from the moment the servers are created, until you destroy them. Check the provider's price for this size and region.`}
            </Alert>
          )}
          <Group justify="flex-end">
            <Button variant="default" onClick={onClose}>
              Cancel
            </Button>
            <Button
              loading={provision.isPending}
              disabled={!accountId || !location || !size || n < 1 || n > 5 || ((tailscale || tailnet) && ts.data?.configured === false)}
              onClick={() =>
                provision.mutate(
                  { account_id: Number(accountId), count: n, size: size!, location: location!, tailscale: tailscale || tailnet },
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
