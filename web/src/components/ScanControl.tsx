import { Badge, Button, Group, Text, Tooltip } from '@mantine/core'
import { notifications } from '@mantine/notifications'
import { IconRefresh } from '@tabler/icons-react'
import { useMutation, useQueryClient } from '@tanstack/react-query'

import { triggerScan } from '../api'
import { formatRelative } from '../format'
import { scanStatusColor, useScans } from '../scans'

export function ScanControl() {
  const queryClient = useQueryClient()
  const { data } = useScans()
  const running = !!data?.runningId
  const last = data?.scans.find((s) => s.status !== 'running')

  const mutation = useMutation({
    mutationFn: triggerScan,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['scans'] }),
    onError: (err) => notifications.show({ color: 'red', title: 'Scan not started', message: err.message }),
  })

  return (
    <Group gap="sm">
      {last && (
        <Tooltip label={last.error || `${last.resourceCount} resources, ${last.errors.length} collector errors`}>
          <Group gap={6}>
            {last.accountId && (
              <Text size="sm" c="dimmed">
                Account {last.accountId}
              </Text>
            )}
            <Badge color={scanStatusColor[last.status]} variant="light">
              {last.status}
            </Badge>
            <Text size="sm" c="dimmed">
              {formatRelative(last.finishedAt)}
            </Text>
          </Group>
        </Tooltip>
      )}
      <Button
        size="xs"
        leftSection={<IconRefresh size={14} />}
        loading={running || mutation.isPending}
        loaderProps={{ type: 'dots' }}
        onClick={() => mutation.mutate()}
      >
        Scan now
      </Button>
    </Group>
  )
}
