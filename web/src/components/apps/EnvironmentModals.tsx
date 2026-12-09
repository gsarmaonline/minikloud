import { Button, Group, Modal, Select, Stack, Text, TextInput } from '@mantine/core'
import { useState } from 'react'

import type { App } from '../../api'
import { useAddToEnvironment, useCreateEnvironment, useEnvironments } from '../../apps'
import { useClusters } from '../../clusters'

/** NewEnvironmentModal makes an environment: a name, and where its apps go by default. */
export function NewEnvironmentModal({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const create = useCreateEnvironment()
  const { data: clusters } = useClusters()
  const [name, setName] = useState('')
  const [clusterId, setClusterId] = useState<string | null>(null)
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
        <Group justify="flex-end">
          <Button
            disabled={!valid}
            loading={create.isPending}
            onClick={() =>
              create.mutate(
                { name, clusterId: clusterId === null ? null : Number(clusterId) },
                {
                  onSuccess: () => {
                    setName('')
                    setClusterId(null)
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
