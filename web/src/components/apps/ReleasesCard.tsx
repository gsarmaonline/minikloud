import { Alert, Badge, Button, Card, CopyButton, Group, Loader, Stack, Switch, Table, Text, Tooltip } from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconArrowBackUp, IconCheck, IconCopy, IconFileText, IconRefresh } from '@tabler/icons-react'

import type { App, Release } from '../../api'
import { useHook, useHookSigning, useReleases, useRollback, useRotateHook } from '../../apps'
import { formatRelative } from '../../format'
import { confirmApp } from './confirm'

const statusColor = { running: 'blue', succeeded: 'green', failed: 'red', '': 'gray' } as const

/** A short form of an image: the service's tag or digest, not the registry path. */
function shortImage(image: string) {
  const digest = image.match(/@sha256:([0-9a-f]{12})/)
  if (digest) return `sha256:${digest[1]}`
  return image.replace(/^localhost:5000\/[^/]+\//, '').replace(/^[^/]+\.[^/]+\//, '')
}

export function ReleasesCard({
  app,
  onShowLog,
  onStarted,
}: {
  app: App
  onShowLog: (jobId: number) => void
  onStarted: (jobId: number) => void
}) {
  const releases = useReleases(app.id, true)
  const rollback = useRollback(app.id)
  const list = releases.data ?? []
  const deploying = app.status === 'deploying'
  // The newest release is what runs now, if it deployed.
  const current = list[0]

  const confirm = (r: Release) =>
    confirmApp(app, {
      title: `Roll back ${app.name} to release ${r.version}?`,
      children: (
        <Text size="sm">
          This runs the services of release {r.version} again, with the images it ran, and builds nothing. Data
          services and the stored spec stay as they are, so the next ordinary deploy builds from the spec again.
        </Text>
      ),
      label: 'Roll back',
      onConfirm: (confirm) => rollback.mutate({ release: r.id, confirm }, { onSuccess: (job) => onStarted(job.id) }),
    })

  if (!releases.isPending && list.length === 0) return null

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <div>
          <Text fw={600}>Releases</Text>
          <Text size="xs" c="dimmed">
            The last 10 deploys that changed something. A deploy that changed nothing is not a new release.
          </Text>
        </div>
        {releases.isFetching && <Loader size="xs" />}
      </Group>
      {releases.isError && (
        <Alert color="red" mx="md" mb="md">
          {releases.error.message}
        </Alert>
      )}
      {list.length > 0 && (
        <Table.ScrollContainer minWidth={640}>
          <Table verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Release</Table.Th>
                <Table.Th>Images</Table.Th>
                <Table.Th>When</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {list.map((r) => (
                <Table.Tr key={r.id}>
                  <Table.Td>
                    <Group gap="xs">
                      <Text size="sm" fw={500}>
                        #{r.version}
                      </Text>
                      <Badge color={statusColor[r.status]} variant="light">
                        {r.status || 'unknown'}
                      </Badge>
                      {r === current && r.status === 'succeeded' && (
                        <Badge color="gray" variant="outline">
                          current
                        </Badge>
                      )}
                    </Group>
                    <Text size="xs" c="dimmed">
                      {r.trigger === 'webhook' ? 'from a push' : r.trigger === 'rollback' ? 'rollback' : r.trigger === 'promote' ? 'promoted' : 'deployed by hand'}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    {Object.entries(r.images)
                      .sort(([a], [b]) => a.localeCompare(b))
                      .map(([name, image]) => (
                        <Text key={name} size="xs" ff="monospace">
                          {name}: {shortImage(image)}
                        </Text>
                      ))}
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {formatRelative(r.created_at)}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Group gap="xs" justify="flex-end" wrap="nowrap">
                      {r.job_id !== null && (
                        <Button size="xs" variant="subtle" color="gray" leftSection={<IconFileText size={14} />} onClick={() => onShowLog(r.job_id!)}>
                          Log
                        </Button>
                      )}
                      {r !== current && r.status === 'succeeded' && (
                        <Button
                          size="xs"
                          variant="default"
                          leftSection={<IconArrowBackUp size={14} />}
                          disabled={deploying || rollback.isPending}
                          onClick={() => confirm(r)}
                        >
                          Roll back
                        </Button>
                      )}
                    </Group>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </Card>
  )
}

/** The URL a Git host calls on a push to deploy the app. */
export function PushDeployCard({ app }: { app: App }) {
  const hook = useHook(app.id)
  const rotate = useRotateHook(app.id)
  const signing = useHookSigning(app.id)
  if (!hook.data?.builds) return null
  const url = `${window.location.origin}${hook.data.path}`

  const confirmRotate = () =>
    modals.openConfirmModal({
      title: 'Create a new webhook URL?',
      children: <Text size="sm">The old URL stops working. Update it in your Git host.</Text>,
      labels: { confirm: 'Create new URL', cancel: 'Cancel' },
      onConfirm: () => rotate.mutate(),
    })

  return (
    <Card withBorder padding="lg">
      <Stack gap="xs">
        <div>
          <Text fw={600}>Deploy on push</Text>
          <Text size="sm" c="dimmed">
            Add this URL as a webhook in your Git host (GitHub: Settings → Webhooks, content type JSON, push events;
            GitLab: Settings → Webhooks). A push to the branch a service builds deploys that service at the pushed
            commit; a push to any other branch or repository does nothing. Pushes that arrive during a deploy are
            merged into one more deploy. The URL contains a secret, so keep it private. minikloud must be reachable
            from your Git host.
          </Text>
        </div>
        <Group wrap="nowrap">
          <Text size="sm" ff="monospace" style={{ wordBreak: 'break-all' }}>
            {url}
          </Text>
          <CopyButton value={url}>
            {({ copied, copy }) => (
              <Tooltip label={copied ? 'Copied' : 'Copy'}>
                <Button size="xs" variant="default" onClick={copy} leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}>
                  {copied ? 'Copied' : 'Copy'}
                </Button>
              </Tooltip>
            )}
          </CopyButton>
          <Button size="xs" variant="subtle" color="gray" onClick={confirmRotate} loading={rotate.isPending} leftSection={<IconRefresh size={14} />}>
            New URL
          </Button>
        </Group>
        <Group wrap="nowrap" mt="xs">
          <div style={{ minWidth: 0 }}>
            <Text size="sm" fw={500}>
              Signing secret
            </Text>
            <Text size="xs" c="dimmed">
              Give it to your Git host (GitHub: the Secret field; GitLab: Secret token). A push whose signature does not
              match is always refused.
            </Text>
            <Text size="sm" ff="monospace" style={{ wordBreak: 'break-all' }}>
              {hook.data.secret}
            </Text>
          </div>
          <CopyButton value={hook.data.secret ?? ''}>
            {({ copied, copy }) => (
              <Button size="xs" variant="default" onClick={copy} leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}>
                {copied ? 'Copied' : 'Copy'}
              </Button>
            )}
          </CopyButton>
          <Button
            size="xs"
            variant="subtle"
            color="gray"
            loading={signing.rotateSecret.isPending}
            leftSection={<IconRefresh size={14} />}
            onClick={() =>
              modals.openConfirmModal({
                title: 'Create a new signing secret?',
                children: <Text size="sm">The old one stops working. Update it in your Git host.</Text>,
                labels: { confirm: 'Create new secret', cancel: 'Cancel' },
                onConfirm: () => signing.rotateSecret.mutate(),
              })
            }
          >
            New secret
          </Button>
        </Group>
        <Switch
          label="Only accept signed pushes"
          description="Refuse a push that carries no signature, so a leaked URL alone cannot start a deploy. Turn it on once your Git host has the signing secret."
          checked={hook.data.require_signed}
          disabled={signing.setRequired.isPending}
          onChange={(e) => signing.setRequired.mutate(e.currentTarget.checked)}
        />
        {window.location.hostname === 'localhost' && (
          <Alert color="yellow" variant="light">
            You are viewing minikloud as localhost. Replace it with an address your Git host can reach.
          </Alert>
        )}
      </Stack>
    </Card>
  )
}
