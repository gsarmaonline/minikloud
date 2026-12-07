import { Alert, Badge, Code, Group, Loader, Modal, ScrollArea, Stack, Text } from '@mantine/core'
import { useEffect, useRef } from 'react'

import { useJob } from '../../clusters'

const statusColor = { running: 'blue', succeeded: 'green', failed: 'red' } as const

const titles: Record<string, string> = {
  'k3s-install': 'Install k3s',
  'k3s-uninstall': 'Uninstall k3s',
  'platform-apply': 'Apply platform',
  'app-deploy': 'Deploy app',
  'app-backup': 'Back up',
  'app-restore': 'Restore from backup',
}

export function JobLogModal({
  jobId,
  nodeName,
  onClose,
}: {
  jobId: number | null
  nodeName?: string
  onClose: () => void
}) {
  const { data: job } = useJob(jobId)
  const viewport = useRef<HTMLDivElement>(null)

  // Follow the log as it grows.
  useEffect(() => {
    viewport.current?.scrollTo({ top: viewport.current.scrollHeight })
  }, [job?.log])

  return (
    <Modal
      opened={jobId !== null}
      onClose={onClose}
      size="xl"
      title={
        <Group gap="sm">
          <Text fw={600}>
            {job ? titles[job.kind] ?? job.kind : 'Job'}
            {nodeName && ` on ${nodeName}`}
          </Text>
          {job && (
            <Badge color={statusColor[job.status]} variant="light" leftSection={job.status === 'running' ? <Loader size={10} color="blue" /> : undefined}>
              {job.status}
            </Badge>
          )}
        </Group>
      }
    >
      <Stack>
        {job?.status === 'failed' && job.error && (
          <Alert color="red" title="Failed">
            {job.error}
          </Alert>
        )}
        <ScrollArea h={420} viewportRef={viewport} type="auto">
          <Code block style={{ whiteSpace: 'pre-wrap', minHeight: 420 }}>
            {job ? job.log || 'Starting…' : 'Loading…'}
          </Code>
        </ScrollArea>
        {job?.status === 'running' && (
          <Text size="xs" c="dimmed">
            You can close this window. The job keeps running on the server.
          </Text>
        )}
      </Stack>
    </Modal>
  )
}
