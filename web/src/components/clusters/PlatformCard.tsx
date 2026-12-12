import {
  ActionIcon,
  Alert,
  Badge,
  Button,
  Card,
  Group,
  List,
  Loader,
  PasswordInput,
  Stack,
  Switch,
  Table,
  Text,
  TextInput,
  Tooltip,
} from '@mantine/core'
import { modals } from '@mantine/modals'
import { notifications } from '@mantine/notifications'
import { IconExternalLink, IconFileText, IconRefresh } from '@tabler/icons-react'
import { Link } from 'react-router'

import type { Platform, PlatformComponent } from '../../api'
import { useState } from 'react'

import {
  useApplyPlatform,
  useOffsite,
  usePlatform,
  useAlerts,
  useSetAlerts,
  useSetOffsite,
  useTestAlerts,
  useTestOffsite,
  useSetPlatformAddons,
  useSetIssuer,
  useSetTLS,
} from '../../clusters'

const actionBadge: Record<PlatformComponent['action'], { label: string; color: string }> = {
  none: { label: 'Installed', color: 'green' },
  install: { label: 'To install', color: 'blue' },
  upgrade: { label: 'To upgrade', color: 'violet' },
  update: { label: 'Settings changed', color: 'yellow' },
  remove: { label: 'To remove', color: 'red' },
  absent: { label: 'Off', color: 'gray' },
}

function summary(p: Platform) {
  if (p.applied === '') return 'Not applied yet'
  if (p.changes === 0) return 'Up to date'
  return `${p.changes} ${p.changes === 1 ? 'change' : 'changes'} to apply`
}

function changeLine(c: PlatformComponent) {
  switch (c.action) {
    case 'install':
      return `Install ${c.title} ${c.version}`
    case 'upgrade':
      return `Upgrade ${c.title} from ${c.installed} to ${c.version}`
    case 'update':
      return `Update the settings of ${c.title}`
    case 'remove':
      // The issuer shares cert-manager's namespace, which stays.
      return c.conditional
        ? `Remove the ${c.title}. Certificates already issued keep working until they expire.`
        : `Remove ${c.title} and delete its data (namespace ${c.namespace})`
    default:
      return null
  }
}

function CertificatesSection({ clusterId, email, staging }: { clusterId: number; email: string; staging: boolean }) {
  const setTLS = useSetTLS(clusterId)
  // The user's edit; null shows the saved value.
  const [draft, setDraft] = useState<{ email: string; staging: boolean } | null>(null)
  const value = draft ?? { email, staging }
  const dirty = draft !== null && (draft.email.trim() !== email || (draft.email.trim() !== '' && draft.staging !== staging))
  return (
    <Stack gap="xs" p="md" style={{ borderTop: '1px solid var(--mantine-color-default-border)' }}>
      <div>
        <Text fw={600} size="sm">
          Certificates
        </Text>
        <Text size="sm" c="dimmed">
          With a contact email, apps with domains are served over HTTPS with free Let&apos;s Encrypt
          certificates. Each domain must point at this cluster&apos;s nodes, and ports 80 and 443 must be
          reachable from the internet. Leave it empty to serve over HTTP only.
        </Text>
      </div>
      <Group align="flex-end" gap="md">
        <TextInput
          label="Contact email"
          placeholder="ops@example.com"
          w={280}
          value={value.email}
          onChange={(e) => setDraft({ ...value, email: e.currentTarget.value })}
        />
        <Switch
          label="Staging (untrusted test certificates)"
          checked={value.staging}
          disabled={value.email.trim() === ''}
          onChange={(e) => setDraft({ ...value, staging: e.currentTarget.checked })}
        />
        <Button
          size="xs"
          disabled={!dirty}
          loading={setTLS.isPending}
          onClick={() =>
            setTLS.mutate(
              { email: value.email.trim(), staging: value.staging },
              { onSuccess: () => setDraft(null) },
            )
          }
        >
          Save
        </Button>
      </Group>
      <Text size="xs" c="dimmed">
        Saving changes nothing on the cluster until you apply the platform. Apps then get certificates the
        next time they are deployed.
      </Text>
    </Stack>
  )
}

const emptyOffsite = {
  endpoint: '',
  region: '',
  bucket: '',
  prefix: '',
  access_key_id: '',
  secret_access_key: '',
  encrypt: false,
  encryption_password: '',
}

function AlertsSection({ clusterId }: { clusterId: number }) {
  const { data, isPending } = useAlerts(clusterId)
  const set = useSetAlerts(clusterId)
  const test = useTestAlerts(clusterId)
  const [url, setUrl] = useState('')
  if (isPending || !data) return null
  return (
    <Stack gap="xs" p="md" style={{ borderTop: '1px solid var(--mantine-color-default-border)' }}>
      <div>
        <Group gap="xs">
          <Text fw={600} size="sm">
            Alerts
          </Text>
          <Badge variant="light" color={data.enabled ? 'green' : 'gray'}>
            {data.enabled ? `on · ${data.host}` : 'off'}
          </Badge>
        </Group>
        <Text size="sm" c="dimmed">
          Send a message to a webhook (a Slack, Mattermost or Discord incoming webhook, or any URL that accepts a JSON
          POST) when a deploy or backup fails, a pod keeps crashing or cannot pull its image, and when it recovers.
          Pods are checked every two minutes. The URL is kept sealed and is not shown again.
        </Text>
      </div>
      <Group align="flex-end" gap="md">
        <TextInput
          label="Webhook URL"
          placeholder={data.enabled ? 'Unchanged' : 'https://hooks.slack.com/services/…'}
          w={420}
          value={url}
          onChange={(e) => setUrl(e.currentTarget.value)}
        />
        <Button size="xs" disabled={url.trim() === ''} loading={set.isPending} onClick={() => set.mutate(url.trim(), { onSuccess: () => setUrl('') })}>
          Save
        </Button>
        {data.enabled && (
          <>
            <Button
              size="xs"
              variant="default"
              loading={test.isPending}
              onClick={() =>
                test.mutate(undefined, {
                  onSuccess: (r) =>
                    notifications.show(
                      r.ok
                        ? { color: 'green', title: 'Sent', message: 'The webhook accepted a test alert.' }
                        : { color: 'red', title: 'The webhook did not accept it', message: r.error ?? '' },
                    ),
                })
              }
            >
              Send test
            </Button>
            <Button size="xs" variant="default" color="red" loading={set.isPending} onClick={() => set.mutate('')}>
              Turn off
            </Button>
          </>
        )}
      </Group>
    </Stack>
  )
}

function OffsiteSection({ clusterId }: { clusterId: number }) {
  const { data, isPending } = useOffsite(clusterId)
  const set = useSetOffsite(clusterId)
  const test = useTestOffsite(clusterId)
  // The user's edit; null shows what is saved.
  const [draft, setDraft] = useState<typeof emptyOffsite | null>(null)
  if (isPending || !data) return null
  const saved = { ...emptyOffsite, ...data, secret_access_key: '', encryption_password: '' }
  const v = draft ?? saved
  const edit = (patch: Partial<typeof emptyOffsite>) => setDraft({ ...v, ...patch })
  const dirty = draft !== null && JSON.stringify(draft) !== JSON.stringify(saved)
  // The password is kept when it is left blank for a target that already encrypts.
  const passwordOk = !v.encrypt || v.encryption_password.length >= 12 || (data.enabled && data.encrypt && v.encryption_password === '')
  const canSave = dirty && passwordOk && v.bucket.trim() !== '' && v.access_key_id.trim() !== '' && (v.endpoint.trim() !== '' || v.region.trim() !== '')
  return (
    <Stack gap="xs" p="md" style={{ borderTop: '1px solid var(--mantine-color-default-border)' }}>
      <div>
        <Group gap="xs">
          <Text fw={600} size="sm">
            Offsite backups
          </Text>
          <Badge variant="light" color={data.enabled ? 'green' : 'gray'}>
            {data.enabled ? 'on' : 'off'}
          </Badge>
        </Group>
        <Text size="sm" c="dimmed">
          Copy every backup to an S3-compatible bucket (AWS S3, Backblaze B2, Cloudflare R2, MinIO and others), so
          they survive the loss of the cluster. Each database writes under <code>folder/app/database/</code> and
          keeps as many backups there as its retention says. Turn on encryption below to keep the bucket's owner and
          anyone who reaches it from reading them.
        </Text>
      </div>
      <Group align="flex-start" gap="md">
        <TextInput
          label="Bucket"
          placeholder="my-backups"
          w={200}
          value={v.bucket}
          onChange={(e) => edit({ bucket: e.currentTarget.value })}
        />
        <TextInput
          label="Region"
          description="AWS S3 or similar"
          placeholder="eu-west-1"
          w={160}
          value={v.region}
          onChange={(e) => edit({ region: e.currentTarget.value })}
        />
        <TextInput
          label="Endpoint"
          description="Empty for AWS S3. Use https unless it is on a private network."
          placeholder="https://s3.example.com"
          w={280}
          value={v.endpoint}
          onChange={(e) => edit({ endpoint: e.currentTarget.value })}
        />
        <TextInput
          label="Folder"
          description="Optional"
          placeholder="minikloud"
          w={160}
          value={v.prefix}
          onChange={(e) => edit({ prefix: e.currentTarget.value })}
        />
      </Group>
      <Group align="flex-start" gap="md">
        <Switch
          mt={28}
          label="Encrypt backups"
          checked={v.encrypt}
          onChange={(e) => edit({ encrypt: e.currentTarget.checked })}
        />
        {v.encrypt && (
          <PasswordInput
            label="Encryption password"
            description={
              data.enabled && data.encrypt
                ? 'Leave empty to keep the saved one. Changing it makes older offsite backups unreadable.'
                : 'At least 12 characters. Keep a copy outside minikloud: without it the backups cannot be read.'
            }
            placeholder={data.enabled && data.encrypt ? 'Unchanged' : ''}
            w={420}
            value={v.encryption_password}
            onChange={(e) => edit({ encryption_password: e.currentTarget.value })}
          />
        )}
      </Group>
      <Group align="flex-end" gap="md">
        <TextInput
          label="Access key id"
          w={240}
          value={v.access_key_id}
          onChange={(e) => edit({ access_key_id: e.currentTarget.value })}
        />
        <PasswordInput
          label="Secret access key"
          placeholder={data.enabled ? 'Unchanged' : ''}
          w={280}
          value={v.secret_access_key}
          onChange={(e) => edit({ secret_access_key: e.currentTarget.value })}
        />
        <Button
          size="xs"
          disabled={!canSave}
          loading={set.isPending}
          onClick={() =>
            set.mutate(
              { ...v, bucket: v.bucket.trim(), region: v.region.trim(), endpoint: v.endpoint.trim(), prefix: v.prefix.trim() },
              { onSuccess: () => setDraft(null) },
            )
          }
        >
          Save
        </Button>
        <Button
          size="xs"
          variant="default"
          disabled={!(v.bucket.trim() !== '' && v.access_key_id.trim() !== '' && (v.endpoint.trim() !== '' || v.region.trim() !== ''))}
          loading={test.isPending}
          onClick={() =>
            test.mutate({ ...v, bucket: v.bucket.trim(), region: v.region.trim(), endpoint: v.endpoint.trim(), prefix: v.prefix.trim() })
          }
        >
          Test connection
        </Button>
        {data.enabled && (
          <Button
            size="xs"
            variant="default"
            color="red"
            loading={set.isPending}
            onClick={() =>
              modals.openConfirmModal({
                title: 'Turn off offsite backups?',
                children: (
                  <Text size="sm">
                    New backups stay on the cluster only. What is already in the bucket is not deleted.
                  </Text>
                ),
                labels: { confirm: 'Turn off', cancel: 'Cancel' },
                onConfirm: () => set.mutate({}, { onSuccess: () => setDraft(null) }),
              })
            }
          >
            Turn off
          </Button>
        )}
      </Group>
      {test.data && (
        <Alert color={test.data.ok ? 'green' : 'red'} variant="light" title={test.data.ok ? 'Connected' : 'Could not use the bucket'}>
          <Text size="xs" ff="monospace" style={{ whiteSpace: 'pre-wrap' }}>
            {test.data.output}
          </Text>
        </Alert>
      )}
      <Text size="xs" c="dimmed">
        Test connection writes a small file to the bucket from the cluster and deletes it again, without saving
        anything. Apps use the saved target from their next deploy.
      </Text>
    </Stack>
  )
}

// A cluster minikloud did not install has no bundle: its ingress and
// cert-manager are the owner's. What minikloud still needs from it is an issuer
// to ask for certificates, and the settings that live in minikloud itself.
function UnmanagedPlatform({ clusterId, issuer }: { clusterId: number; issuer: string }) {
  const set = useSetIssuer(clusterId)
  const [draft, setDraft] = useState<string | null>(null)
  const value = draft ?? issuer
  return (
    <Card withBorder padding={0}>
      <Stack gap="xs" p="md">
        <div>
          <Group gap="xs">
            <Text fw={600}>Platform</Text>
            <Badge variant="light" color="gray">
              managed by you
            </Badge>
          </Group>
          <Text size="sm" c="dimmed">
            minikloud did not install this cluster and applies no platform bundle to it. Bring your own ingress
            controller and, for HTTPS, cert-manager. Apps deploy from images (building from Git needs minikloud&apos;s
            registry and BuildKit, which only its own clusters have).
          </Text>
        </div>
        <Group align="flex-end" gap="md">
          <TextInput
            label="Certificate issuer"
            description="Name of a cert-manager ClusterIssuer on the cluster. Empty serves apps over HTTP."
            placeholder="letsencrypt-prod"
            w={380}
            value={value}
            onChange={(e) => setDraft(e.currentTarget.value)}
          />
          <Button
            size="xs"
            disabled={draft === null || draft.trim() === issuer}
            loading={set.isPending}
            onClick={() => set.mutate(value.trim(), { onSuccess: () => setDraft(null) })}
          >
            Save
          </Button>
        </Group>
      </Stack>
      <OffsiteSection clusterId={clusterId} />
      <AlertsSection clusterId={clusterId} />
    </Card>
  )
}

export function PlatformCard({
  clusterId,
  clusterName,
  onShowLog,
}: {
  clusterId: number
  clusterName: string
  onShowLog: (jobId: number) => void
}) {
  const { data: p, isPending, isError, error } = usePlatform(clusterId)
  const setAddons = useSetPlatformAddons(clusterId)
  const apply = useApplyPlatform(clusterId)

  if (isPending) {
    return (
      <Card withBorder>
        <Loader size="sm" />
      </Card>
    )
  }
  if (isError) return <Alert color="red">{error.message}</Alert>
  if (!p.managed) return <UnmanagedPlatform clusterId={clusterId} issuer={p.issuer ?? ''} />

  const running = p.last_job?.status === 'running'
  const addons = p.components.filter((c) => c.optional && c.enabled).map((c) => c.name)
  const toggle = (c: PlatformComponent, on: boolean) =>
    setAddons.mutate(on ? [...addons, c.name] : addons.filter((n) => n !== c.name))

  const changes = p.components.map(changeLine).filter((l): l is string => l !== null)
  const confirmApply = () =>
    modals.openConfirmModal({
      title: `Apply platform bundle ${p.bundle} to ${clusterName}?`,
      children: (
        <Stack gap="xs">
          {changes.length > 0 ? (
            <List size="sm" spacing={2}>
              {changes.map((l) => (
                <List.Item key={l}>{l}</List.Item>
              ))}
            </List>
          ) : (
            <Text size="sm">Nothing changes. minikloud applies every component again, which repairs changes made by hand.</Text>
          )}
          <Text size="sm" c="dimmed">
            Each component must be healthy before the next one starts. If one fails, the apply stops there
            and you can run it again.
          </Text>
        </Stack>
      ),
      labels: { confirm: 'Apply', cancel: 'Cancel' },
      confirmProps: { color: changes.some((l) => l.startsWith('Remove') && l.includes('delete its data')) ? 'red' : undefined },
      onConfirm: () => apply.mutate(undefined, { onSuccess: (job) => onShowLog(job.id) }),
    })

  return (
    <Card withBorder padding={0}>
      <Group justify="space-between" p="md">
        <div>
          <Group gap="xs">
            <Text fw={600}>Platform</Text>
            <Badge variant="light" color="gray">
              bundle {p.bundle}
            </Badge>
            {running && (
              <Badge variant="light" color="blue" leftSection={<Loader size={10} color="blue" />}>
                applying
              </Badge>
            )}
          </Group>
          <Text size="sm" c="dimmed">
            {summary(p)}
            {p.applied !== '' && p.applied !== p.bundle && ` · the cluster runs bundle ${p.applied}`}
          </Text>
        </div>
        <Group gap="xs">
          {p.last_job && (
            <Tooltip label="Show the last log" withArrow>
              <ActionIcon
                variant="subtle"
                color="gray"
                aria-label="Show the last platform log"
                onClick={() => onShowLog(p.last_job!.id)}
              >
                <IconFileText size={16} />
              </ActionIcon>
            </Tooltip>
          )}
          <Tooltip label="Install k3s on a server node first" disabled={p.ready} withArrow>
            <Button
              size="xs"
              leftSection={<IconRefresh size={14} />}
              onClick={confirmApply}
              disabled={!p.ready || running}
              loading={apply.isPending}
              variant={p.changes === 0 && p.applied !== '' ? 'default' : 'filled'}
            >
              {p.changes === 0 && p.applied !== '' ? 'Re-apply' : 'Apply'}
            </Button>
          </Tooltip>
        </Group>
      </Group>

      {p.last_job?.status === 'failed' && (
        <Alert color="red" mx="md" mb="md" title="The last apply failed">
          <Text size="sm">{p.last_job.error}</Text>
        </Alert>
      )}
      {p.unknown.length > 0 && (
        <Alert color="orange" mx="md" mb="md">
          Recorded on this cluster and not in this bundle: {p.unknown.join(', ')}. minikloud leaves them as they are.
        </Alert>
      )}

      <Table.ScrollContainer minWidth={720}>
        <Table verticalSpacing="sm" horizontalSpacing="md">
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Component</Table.Th>
              <Table.Th>Version</Table.Th>
              <Table.Th>State</Table.Th>
              <Table.Th>On</Table.Th>
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {p.components.map((c) => {
              const badge = actionBadge[c.action]
              return (
                <Table.Tr key={c.name}>
                  <Table.Td>
                    <Group gap="xs" wrap="nowrap">
                      {c.installed ? (
                        <Text size="sm" fw={500} component={Link} to={`/clusters/${clusterId}/platform/${c.name}`} c="inherit">
                          {c.title}
                        </Text>
                      ) : (
                        <Text size="sm" fw={500}>
                          {c.title}
                        </Text>
                      )}
                      {c.installed && c.portal && (
                        <Button
                          component="a"
                          href={`/portal/${clusterId}/${c.name}/`}
                          target="_blank"
                          rel="noopener"
                          size="compact-xs"
                          variant="light"
                          rightSection={<IconExternalLink size={12} />}
                        >
                          Open
                        </Button>
                      )}
                    </Group>
                    <Text size="xs" c="dimmed">
                      {c.description}
                    </Text>
                  </Table.Td>
                  <Table.Td style={{ whiteSpace: 'nowrap' }}>
                    <Text size="sm" ff="monospace">
                      {c.action === 'upgrade' ? `${c.installed} → ${c.version}` : c.installed || c.version}
                    </Text>
                  </Table.Td>
                  <Table.Td style={{ whiteSpace: 'nowrap' }}>
                    <Badge color={badge.color} variant="light">
                      {badge.label}
                    </Badge>
                  </Table.Td>
                  <Table.Td>
                    {c.conditional ? (
                      <Text size="xs" c="dimmed">
                        With a certificate email
                      </Text>
                    ) : c.optional ? (
                      <Switch
                        checked={c.enabled}
                        onChange={(e) => toggle(c, e.currentTarget.checked)}
                        disabled={running || setAddons.isPending}
                        aria-label={`Turn ${c.title} ${c.enabled ? 'off' : 'on'}`}
                      />
                    ) : (
                      <Text size="xs" c="dimmed">
                        Always
                      </Text>
                    )}
                  </Table.Td>
                </Table.Tr>
              )
            })}
          </Table.Tbody>
        </Table>
      </Table.ScrollContainer>
      <CertificatesSection clusterId={clusterId} email={p.acme_email} staging={p.acme_staging} />
      <OffsiteSection clusterId={clusterId} />
      <AlertsSection clusterId={clusterId} />
      <Text size="xs" c="dimmed" px="md" py="sm">
        Turning a component on or off changes nothing until you apply. Removing a component deletes its namespace and its
        data.
      </Text>
    </Card>
  )
}
