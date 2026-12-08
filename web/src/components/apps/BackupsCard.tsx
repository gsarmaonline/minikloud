import { Alert, Badge, Button, Card, Group, Loader, Table, Text } from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconDatabaseExport, IconRestore } from '@tabler/icons-react'

import type { App, BackupSetting } from '../../api'
import { useBackupActions, useBackups } from '../../apps'
import { formatBytes, formatRelative } from '../../format'

function policyLine(s: BackupSetting) {
  if (!s.enabled) return 'Backups are off'
  return `${s.schedule} UTC, keeping the last ${s.keep}`
}

export function BackupsCard({ app, onShowLog }: { app: App; onShowLog: (jobId: number) => void }) {
  const deployed = app.deployed_at !== null
  const { data, isPending, isError, error } = useBackups(app.id, true)
  const { backupNow, restore, refresh } = useBackupActions(app.id)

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
    modals.openConfirmModal({
      title: `Restore ${attachment} from ${file}?`,
      children: (
        <Text size="sm">
          This replaces everything in <b>{attachment}</b> with the contents of the backup. The app&apos;s
          processes are stopped while it runs, and started again when it ends. Data written after the backup
          was taken is lost.
        </Text>
      ),
      labels: { confirm: 'Restore', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () =>
        restore.mutate({ attachment, file }, { onSuccess: (job) => onShowLog(job.id) }),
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
                </Table.Td>
                <Table.Td>
                  <Group justify="flex-end">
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
