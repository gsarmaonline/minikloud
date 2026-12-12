import { Alert, Badge, Button, Card, Code, CopyButton, Group, Modal, Stack, Text } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { modals } from '@mantine/modals'
import { IconCloud, IconDownload, IconKey, IconLockOpen, IconRefresh } from '@tabler/icons-react'

import { api, type CloudStatus, type Job, type TerraformState } from '../../api'
import { useAdoptCluster, useCloudStatus, useNewStateToken, useReconcileCloud, useUnlockState } from '../../clusters'

const STATUS: Record<CloudStatus['status'], { color: string; label: string }> = {
  in_sync: { color: 'green', label: 'As wanted' },
  pending: { color: 'blue', label: 'Making it so' },
  drifted: { color: 'orange', label: 'Drifted' },
  failed: { color: 'red', label: 'Gave up' },
}

/** Shows the Terraform of a state, with the token it was just given. */
function StateAccessModal({ state, onClose }: { state: TerraformState | null; onClose: () => void }) {
  return (
    <Modal opened={state !== null} onClose={onClose} title="Run Terraform against this cluster" size="lg">
      {state && (
        <Stack gap="sm">
          <Alert color="yellow" title="This is the only time the token is shown">
            It replaces the earlier token of the state <b>{state.name}</b>, which stops working.
          </Alert>
          <Text size="sm">Put this in your Terraform configuration:</Text>
          <Code block>{state.backend}</Code>
          <Text size="sm">and give Terraform the token as the password:</Text>
          <Code block>{`export TF_HTTP_PASSWORD=${state.token}`}</Code>
          <Group justify="flex-end">
            <CopyButton value={`export TF_HTTP_PASSWORD=${state.token}`}>
              {({ copied, copy }) => (
                <Button variant="default" onClick={copy}>
                  {copied ? 'Copied' : 'Copy the token'}
                </Button>
              )}
            </CopyButton>
            <Button onClick={onClose}>Done</Button>
          </Group>
        </Stack>
      )}
    </Modal>
  )
}

/**
 * What the cluster's cloud servers should be, how they are, and what to do
 * about it. It is not there for a cluster minikloud made no servers for.
 */
export function CloudStatusCard({ clusterId, onShowLog }: { clusterId: number; onShowLog: (job: Job) => void }) {
  const { data: s } = useCloudStatus(clusterId)
  const reconcile = useReconcileCloud()
  const adopt = useAdoptCluster()
  const unlock = useUnlockState()
  const token = useNewStateToken()
  const [access, accessModal] = useDisclosure()

  if (!s) return null
  const st = STATUS[s.status]
  const retry = s.status === 'pending' && s.attempts > 0

  const confirmAdopt = () =>
    modals.openConfirmModal({
      title: 'Manage these servers with Terraform?',
      children: (
        <Stack gap="xs">
          <Text size="sm">
            minikloud puts the servers and their firewall into a Terraform state that it keeps, as they are. It first
            plans that, and stops if the plan would destroy or replace anything or change a server.
          </Text>
          <Text size="sm">
            Afterwards, new servers are made with Terraform, and you can run <Code>terraform</Code> against the same
            state yourself.
          </Text>
        </Stack>
      ),
      labels: { confirm: 'Manage with Terraform', cancel: 'Cancel' },
      onConfirm: () => adopt.mutate(clusterId, { onSuccess: onShowLog }),
    })

  const confirmUnlock = () =>
    modals.openConfirmModal({
      title: 'Clear the lock?',
      children: (
        <Text size="sm">
          Terraform locks the state while it works. Clear it only if the run that took it is over, for instance
          because it crashed. Clearing it under a run that still works can corrupt the state.
        </Text>
      ),
      labels: { confirm: 'Clear the lock', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => s.state && unlock.mutate(s.state),
    })

  return (
    <Card withBorder>
      <Stack gap="sm">
        <Group justify="space-between" wrap="nowrap">
          <Group gap="xs">
            <IconCloud size={18} />
            <Text fw={600}>Cloud servers</Text>
            <Badge color={st.color} variant="light">
              {s.working ? 'Working…' : st.label}
            </Badge>
            <Badge variant="outline" color="gray">
              {s.driver === 'terraform' ? 'Terraform' : `${s.provider} API`}
            </Badge>
          </Group>
          <Text size="sm" c="dimmed">
            {s.actual} of {s.wanted} {s.size && `· ${s.size}`} {s.location && `· ${s.location}`}
          </Text>
        </Group>

        {s.message && (
          <Alert color={s.status === 'drifted' ? 'orange' : s.status === 'failed' ? 'red' : 'blue'} p="xs">
            <Text size="sm">{s.message}</Text>
            {s.status === 'drifted' && (
              <Text size="xs" c="dimmed" mt={4}>
                minikloud reports this and changes nothing. A server that is gone can be replaced from its menu below.
              </Text>
            )}
            {retry && !s.working && s.next_attempt && (
              <Text size="xs" c="dimmed" mt={4}>
                Failed {s.attempts} time(s). It tries again at {new Date(s.next_attempt).toLocaleTimeString()}.
              </Text>
            )}
            {s.status === 'failed' && (
              <Text size="xs" c="dimmed" mt={4}>
                minikloud stopped trying after {s.attempts} failures.
              </Text>
            )}
          </Alert>
        )}

        <Group gap="xs">
          {(s.status === 'pending' || s.status === 'failed') && (
            <Button
              size="xs"
              variant="default"
              leftSection={<IconRefresh size={14} />}
              loading={reconcile.isPending}
              disabled={s.working}
              onClick={() => reconcile.mutate(clusterId, { onSuccess: onShowLog })}
            >
              Try again now
            </Button>
          )}
          {s.can_adopt && (
            <Button size="xs" variant="default" loading={adopt.isPending} disabled={s.working} onClick={confirmAdopt}>
              Manage with Terraform
            </Button>
          )}
          {s.can_export && (
            <Button
              size="xs"
              variant="default"
              leftSection={<IconDownload size={14} />}
              component="a"
              href={api.terraformExportUrl(clusterId)}
            >
              Terraform files
            </Button>
          )}
          {s.driver === 'terraform' && s.state && (
            <>
              <Button
                size="xs"
                variant="default"
                leftSection={<IconKey size={14} />}
                loading={token.isPending}
                onClick={() => token.mutate(s.state!, { onSuccess: accessModal.open })}
              >
                Run Terraform yourself
              </Button>
              {s.state_locked && (
                <Button size="xs" variant="default" color="red" leftSection={<IconLockOpen size={14} />} onClick={confirmUnlock}>
                  Clear the lock
                </Button>
              )}
            </>
          )}
        </Group>
      </Stack>
      <StateAccessModal state={accessOpen(access, token.data)} onClose={accessModal.close} />
    </Card>
  )
}

function accessOpen(open: boolean, state: TerraformState | undefined): TerraformState | null {
  return open && state ? state : null
}
