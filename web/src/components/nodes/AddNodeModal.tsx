import { Button, Group, Modal, NumberInput, Stack, TextInput } from '@mantine/core'
import { useForm } from '@mantine/form'

import { useCreateNode } from '../../nodes'
import {
  SSHAccessFields,
  sshAccessInitial,
  sshAccessValidate,
  toNodeAuth,
} from './SSHAccessFields'

export function AddNodeModal({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const create = useCreateNode()

  const form = useForm({
    mode: 'controlled',
    initialValues: { name: '', host: '', port: 22, ...sshAccessInitial },
    validate: {
      name: (v) =>
        /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(v.trim())
          ? null
          : 'Lowercase letters, digits, and hyphens',
      host: (v) => (v.trim() ? null : 'Enter a hostname or IP address'),
      ...sshAccessValidate,
    },
  })

  const close = () => {
    form.reset()
    onClose()
  }

  return (
    <Modal opened={opened} onClose={close} title="Add node" size="lg">
      <form
        onSubmit={form.onSubmit((v) =>
          create.mutate(
            { name: v.name.trim(), host: v.host.trim(), port: v.port, ...toNodeAuth(v) },
            { onSuccess: close },
          ),
        )}
      >
        <Stack>
          <TextInput
            label="Name"
            placeholder="web-1"
            data-autofocus
            key={form.key('name')}
            {...form.getInputProps('name')}
          />
          <Group grow align="flex-start">
            <TextInput
              label="Host"
              placeholder="203.0.113.10"
              key={form.key('host')}
              {...form.getInputProps('host')}
            />
            <NumberInput
              label="SSH port"
              min={1}
              max={65535}
              maw={120}
              key={form.key('port')}
              {...form.getInputProps('port')}
            />
          </Group>

          <SSHAccessFields form={form} />

          <Group justify="flex-end">
            <Button variant="default" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" loading={create.isPending}>
              Add node
            </Button>
          </Group>
        </Stack>
      </form>
    </Modal>
  )
}
