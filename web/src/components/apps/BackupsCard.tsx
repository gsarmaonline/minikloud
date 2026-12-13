import { Alert, Badge, Button, Card, Group, Loader, Menu, Table, Text } from '@mantine/core'
import { IconChevronDown, IconDatabaseExport, IconRestore, IconShieldCheck } from '@tabler/icons-react'

import type { App, BackupCheck, BackupSetting } from '../../api'
import { useBackupActions, useBackups } from '../../apps'
import { formatBytes, formatRelative } from '../../format'
import { confirmApp } from './confirm'

function policyLine(s: BackupSetting) {
  if (!s.enabled) return 'Backups are off'
  return `${s.schedule} UTC, keeping the last ${s.keep}`
}

const checkColor = { ok: 'green', failed: 'red', skipped: 'gray' } as const

function CheckLine({ check }: { check?: BackupCheck }) {
  if (!check) return <Text size="xs" c="dimmed">Never tested. minikloud tests a restore every week.</Text>
  const what = check.status === 'ok' ? 'restores' : check.status === 'failed' ? 'did not restore' : 'not tested'
  return (
    <Group gap={6} wrap="nowrap" align="flex-start">
      <Badge variant="light" color={checkColor[check.status]} size="xs">
        {what}
      </Badge>
      <Text size="xs" c="dimmed">
        {check.file && <span style={{ fontFamily: 'monospace' }}>{check.file}</span>} ({check.source === 'offsite' ? 'bucket copy' : 'cluster copy'},{' '}
        {formatRelative(check.checked_at)}): {check.detail}
      </Text>
    </Group>
  )
}

export function BackupsCard({ app, onShowLog }: { app: App; onShowLog: (jobId: number) => void }) {
  const deployed = app.deployed_at !== null
  const { data, isPending, isError, error } = useBackups(app.id, true)
  const { backupNow, restore, verify, refresh } = useBackupActions(app.id)

  if (isPending) {
    return (
      <Card withBorder>
        <Loader size="sm" />
      </Card>
    )
  }
  if (isError) return <Alert color="red">{error.message}</Alert>
  if (data.settings.length === 0) return null

  const busy = app.status === 'deploying'
  const confirmRestore = (attachment: string, file: string) =>
    confirmApp(app, {
      title: `Restore ${attachment} from ${file}?`,
      children: (
        <Text size="sm">
          This replaces everything in <b>{attachment}</b> with the contents of the backup. The app&apos;s
          processes are stopped while it runs, and started again when it ends. Data written after the backup
          was taken is lost.
        </Text>
      ),
      label: 'Restore',
      color: 'red',
      onConfirm: (confirm) =>
        restore.mutate({ attachment, file, confirm }, { onSuccess: (job) => onShowLog(job.id) }),
    })

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <div>
          <Text fw={600}>Backups</Text>
          <Text size="sm" c="dimmed">
            {data.offsite
              ? 'Dumps are kept on a volume in the app’s namespace and copied to the cluster’s offsite bucket. The ones in the bucket stay when the app is deleted.'
              : 'Dumps are kept on a volume in the app’s namespace. They survive a redeploy and are deleted with the app. Set up offsite backups on the cluster page to keep a copy elsewhere.'}
          </Text>
        </div>
        <Button size="xs" variant="subtle" color="gray" onClick={refresh}>
          Refresh
        </Button>
      </Group>
      {data.warnings.map((w) => (
        <Alert key={w} color="yellow" mx="md" mb="sm" py="xs">
          {w}
        </Alert>
      ))}
      {data.error && (
        <Alert color="orange" mx="md" mb="md">
          Could not read the backups from the cluster: {data.error}
        </Alert>
      )}
      <Table.ScrollContainer minWidth={560}>
        <Table verticalSpacing="sm" horizontalSpacing="md">
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Database</Table.Th>
              <Table.Th>Policy</Table.Th>
              <Table.Th />
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {data.settings.map((s) => (
              <Table.Tr key={s.attachment}>
                <Table.Td>
                  <Text size="sm" fw={500}>
                    {s.attachment}
                  </Text>
                  <Badge variant="light" color="gray" size="xs">
                    {s.engine}
                  </Badge>
                </Table.Td>
                <Table.Td>
                  <Text size="sm" c="dimmed">
                    {policyLine(s)}
                  </Text>
                  {s.enabled && <CheckLine check={data.checks.find((c) => c.attachment === s.attachment)} />}
                </Table.Td>
                <Table.Td>
                  <Group justify="flex-end">
                    <Menu disabled={!s.enabled || !deployed || busy} position="bottom-end">
                      <Menu.Target>
                        <Button
                          size="xs"
                          variant="default"
                          leftSection={<IconShieldCheck size={14} />}
                          rightSection={<IconChevronDown size={12} />}
                          disabled={!s.enabled || !deployed || busy}
                          loading={verify.isPending && verify.variables?.attachment === s.attachment}
                        >
                          Test restore
                        </Button>
                      </Menu.Target>
                      <Menu.Dropdown>
                        <Menu.Label>Restores the newest backup into a scratch database, and changes nothing of the app’s data</Menu.Label>
                        <Menu.Item onClick={() => verify.mutate({ attachment: s.attachment, offsite: false }, { onSuccess: (job) => onShowLog(job.id) })}>
                          The copy on the cluster
                        </Menu.Item>
                        {data.offsite && (
                          <Menu.Item onClick={() => verify.mutate({ attachment: s.attachment, offsite: true }, { onSuccess: (job) => onShowLog(job.id) })}>
                            The copy in the bucket
                          </Menu.Item>
                        )}
                      </Menu.Dropdown>
                    </Menu>
                    <Button
                      size="xs"
                      variant="default"
                      leftSection={<IconDatabaseExport size={14} />}
                      disabled={!s.enabled || !deployed || busy}
                      loading={backupNow.isPending && backupNow.variables === s.attachment}
                      onClick={() =>
                        backupNow.mutate(s.attachment, { onSuccess: (job) => onShowLog(job.id) })
                      }
                    >
                      Back up now
                    </Button>
                  </Group>
                </Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </Table.ScrollContainer>

      {deployed && (
        <Table.ScrollContainer minWidth={560}>
          <Table verticalSpacing="xs" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Backup</Table.Th>
                <Table.Th>Taken</Table.Th>
                <Table.Th>Size</Table.Th>
                <Table.Th>Where</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {data.backups.map((b) => (
                <Table.Tr key={b.name}>
                  <Table.Td>
                    <Text size="sm" ff="monospace">
                      {b.name}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {formatRelative(b.taken_at)}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {formatBytes(b.size)}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Group gap={4}>
                      {b.local && (
                        <Badge variant="light" color="gray" size="sm">
                          cluster
                        </Badge>
                      )}
                      {b.offsite && (
                        <Badge variant="light" color="blue" size="sm">
                          bucket
                        </Badge>
                      )}
                    </Group>
                  </Table.Td>
                  <Table.Td>
                    <Group justify="flex-end">
                      <Button
                        size="xs"
                        variant="subtle"
                        color="red"
                        leftSection={<IconRestore size={14} />}
                        disabled={busy}
                        onClick={() => confirmRestore(b.attachment, b.name)}
                      >
                        Restore
                      </Button>
                    </Group>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
      {deployed && data.backups.length === 0 && !data.error && (
        <Text size="sm" c="dimmed" px="md" pb="md">
          No backups yet. The first one runs on schedule, or use Back up now.
        </Text>
      )}
    </Card>
  )
}
