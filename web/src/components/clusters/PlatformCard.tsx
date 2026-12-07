import {
  ActionIcon,
  Alert,
  Badge,
  Button,
  Card,
  Group,
  List,
  Loader,
  Stack,
  Switch,
  Table,
  Text,
  TextInput,
  Tooltip,
} from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconFileText, IconRefresh } from '@tabler/icons-react'

import type { Platform, PlatformComponent } from '../../api'
import { useState } from 'react'

import { useApplyPlatform, usePlatform, useSetPlatformAddons, useSetTLS } from '../../clusters'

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
                    <Text size="sm" fw={500}>
                      {c.title}
                    </Text>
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
      <Text size="xs" c="dimmed" px="md" py="sm">
        Turning a component on or off changes nothing until you apply. Removing a component deletes its namespace and its
        data.
      </Text>
    </Card>
  )
}
