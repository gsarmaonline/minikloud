import { Alert, Button, Checkbox, Code, Group, Loader, Modal, Select, Stack, Table, Text, TextInput } from '@mantine/core'
import { useState } from 'react'

import type { App, Job } from '../../api'
import { useAddToEnvironment, useApps, useCreateEnvironment, useEnvironments, usePromote, usePromotionPlan } from '../../apps'
import { useClusters } from '../../clusters'
import { confirmApp } from './confirm'

/** NewEnvironmentModal makes an environment: a name, and where its apps go by default. */
export function NewEnvironmentModal({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const create = useCreateEnvironment()
  const { data: clusters } = useClusters()
  const [name, setName] = useState('')
  const [clusterId, setClusterId] = useState<string | null>(null)
  const [isProtected, setProtected] = useState(false)
  const valid = /^[a-z0-9]([-a-z0-9]{0,18}[a-z0-9])?$/.test(name)
  return (
    <Modal opened={opened} onClose={onClose} title="New environment">
      <Stack>
        <Text size="sm" c="dimmed">
          An environment is a name for a place apps run in: dev, staging, prod, or anything else. An app in an
          environment is a deployment of its own, with its own namespace, secrets, database and backups.
        </Text>
        <TextInput
          label="Name"
          placeholder="staging"
          description="Lowercase letters, digits and dashes, up to 20."
          value={name}
          error={name !== '' && !valid ? 'Not a valid name' : undefined}
          onChange={(e) => setName(e.currentTarget.value)}
        />
        <Select
          label="Default cluster"
          description="Where this environment's apps go unless you choose another."
          placeholder="None"
          clearable
          data={(clusters ?? []).map((c) => ({ value: String(c.id), label: c.name }))}
          value={clusterId}
          onChange={setClusterId}
        />
        <Checkbox
          label="Protected"
          description="Deploying, rolling back, restoring or deleting an app here needs its name typed, and a push to Git does not deploy it. Use it for production."
          checked={isProtected}
          onChange={(e) => setProtected(e.currentTarget.checked)}
        />
        <Group justify="flex-end">
          <Button
            disabled={!valid}
            loading={create.isPending}
            onClick={() =>
              create.mutate(
                { name, clusterId: clusterId === null ? null : Number(clusterId), isProtected },
                {
                  onSuccess: () => {
                    setName('')
                    setClusterId(null)
                    setProtected(false)
                    onClose()
                  },
                },
              )
            }
          >
            Create environment
          </Button>
        </Group>
      </Stack>
    </Modal>
  )
}

/** AddToEnvironmentModal deploys a copy of an app's spec to another environment. */
export function AddToEnvironmentModal({
  app,
  opened,
  onClose,
  onAdded,
}: {
  app: App
  opened: boolean
  onClose: () => void
  onAdded: (app: App) => void
}) {
  const add = useAddToEnvironment(app.id)
  const { data: envs } = useEnvironments()
  const { data: clusters } = useClusters()
  const [env, setEnv] = useState<string | null>(null)
  const [clusterId, setClusterId] = useState<string | null>(null)
  const chosen = envs?.find((e) => e.name === env)
  const base = app.base || app.name
  return (
    <Modal opened={opened} onClose={onClose} title={`Add ${base} to an environment`}>
      <Stack>
        <Text size="sm" c="dimmed">
          This makes a new app, {env ? `${base}-${env}` : `${base}-<environment>`}, from this spec and its
          environment overrides. Secret values are not copied and a database gets a new password: the new
          environment has to be given its own.
        </Text>
        <Select
          label="Environment"
          placeholder={envs?.length === 0 ? 'Create an environment first' : 'Choose'}
          data={(envs ?? []).filter((e) => e.name !== app.environment).map((e) => ({ value: e.name, label: e.name }))}
          value={env}
          onChange={setEnv}
        />
        <Select
          label="Cluster"
          description={
            chosen?.cluster_id
              ? 'Defaults to the environment’s cluster.'
              : 'Defaults to this app’s cluster.'
          }
          placeholder="Default"
          clearable
          data={(clusters ?? []).map((c) => ({ value: String(c.id), label: c.name }))}
          value={clusterId}
          onChange={setClusterId}
        />
        <Group justify="flex-end">
          <Button
            disabled={env === null}
            loading={add.isPending}
            onClick={() =>
              add.mutate(
                { environment: env!, clusterId: clusterId === null ? undefined : Number(clusterId) },
                { onSuccess: onAdded },
              )
            }
          >
            Add
          </Button>
        </Group>
      </Stack>
    </Modal>
  )
}

/** PromoteModal deploys the images another environment of the app runs. */
export function PromoteModal({
  app,
  opened,
  onClose,
  onStarted,
}: {
  app: App
  opened: boolean
  onClose: () => void
  onStarted: (job: Job) => void
}) {
  const { data: apps } = useApps()
  const [from, setFrom] = useState<string | null>(null)
  const source = from === null ? null : Number(from)
  const plan = usePromotionPlan(app.id, source)
  const promote = usePromote(app.id)
  const siblings = (apps ?? []).filter((a) => a.base === app.base && a.id !== app.id)
  const changes = plan.data ?? []
  return (
    <Modal opened={opened} onClose={onClose} title={`Promote to ${app.name}`} size="lg">
      <Stack>
        <Text size="sm" c="dimmed">
          Deploys the images another environment runs, as they are, so what was tested is what goes live. Everything
          that belongs to {app.environment}, its variables, secrets, replicas, domains and database, stays as it is,
          and nothing is built. The stored spec is not changed.
        </Text>
        <Select
          label="Promote from"
          placeholder={siblings.length === 0 ? 'No other environment has this app' : 'Choose'}
          data={siblings.map((a) => ({ value: String(a.id), label: `${a.environment} (${a.name})` }))}
          value={from}
          onChange={setFrom}
        />
        {plan.isFetching && <Loader size="sm" />}
        {plan.isError && <Alert color="orange">{plan.error.message}</Alert>}
        {changes.length > 0 && (
          <Table withTableBorder verticalSpacing="xs">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Service</Table.Th>
                <Table.Th>Runs now</Table.Th>
                <Table.Th>Will run</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {changes.map((c) => (
                <Table.Tr key={c.service}>
                  <Table.Td>{c.service}</Table.Td>
                  <Table.Td>
                    <Code>{c.current || 'nothing'}</Code>
                  </Table.Td>
                  <Table.Td>
                    <Code>{c.next}</Code>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        )}
        <Group justify="flex-end">
          <Button
            disabled={source === null || changes.length === 0}
            loading={promote.isPending}
            onClick={() =>
              confirmApp(app, {
                title: `Promote to ${app.name}?`,
                children: <Text size="sm">{changes.length} service(s) will be redeployed with the images shown.</Text>,
                label: 'Promote',
                onConfirm: (confirm) => promote.mutate({ from: source!, confirm }, { onSuccess: onStarted }),
              })
            }
          >
            Promote
          </Button>
        </Group>
      </Stack>
    </Modal>
  )
}
