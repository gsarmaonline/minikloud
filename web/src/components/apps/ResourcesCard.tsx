import { Alert, Button, Card, Group, Text } from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconRefresh } from '@tabler/icons-react'

import type { App, Job } from '../../api'
import { useCheckResources, useDeployApp, useResources } from '../../apps'
import { ResourcesList } from './ResourcesList'

/**
 * The cloud resources of an app. Not there when it has none. It says when a
 * deploy stopped because it would destroy something that holds data, and lets
 * the person go ahead on purpose.
 */
export function ResourcesCard({ app, onShowLog }: { app: App; onShowLog: (jobId: number) => void }) {
  const { data } = useResources(app.id)
  const check = useCheckResources(app.id)
  const deploy = useDeployApp(app.id)
  if (!data || data.length === 0) return null

  const blocked = data.find((r) => r.status === 'failed' && r.message?.includes('allowing resource changes'))
  const allowChanges = () =>
    modals.openConfirmModal({
      title: 'Deploy and let it destroy data?',
      children: (
        <Text size="sm">
          Terraform would destroy or replace {blocked?.name}, and the data in it, which cannot be recovered. The plan is
          in the log of the failed deploy. Go ahead only if that is what you want.
        </Text>
      ),
      labels: { confirm: 'Deploy and allow it', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => deploy.mutate({ confirm: app.protected ? app.name : undefined, allowResourceChanges: true }, { onSuccess: (job: Job) => onShowLog(job.id) }),
    })

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <div>
          <Text fw={600}>Cloud resources</Text>
          <Text size="xs" c="dimmed">
            Made by Terraform before the app is deployed. Their outputs reach the app as variables.
          </Text>
        </div>
        <Button size="xs" variant="default" leftSection={<IconRefresh size={14} />} loading={check.isPending} onClick={() => check.mutate()}>
          Check now
        </Button>
      </Group>
      {blocked && (
        <Alert color="red" mx="md" mb="md" title="The deploy stopped before it destroyed data">
          <Text size="sm">{blocked.message}</Text>
          <Button mt="xs" size="xs" color="red" variant="light" onClick={allowChanges}>
            Deploy allowing resource changes
          </Button>
        </Alert>
      )}
      <ResourcesList resources={data} />
    </Card>
  )
}
