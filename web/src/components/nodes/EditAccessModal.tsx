import { Alert, Button, Group, Modal, Stack } from '@mantine/core'
import { useForm } from '@mantine/form'
import { useEffect } from 'react'

import type { Node } from '../../api'
import { useSetNodeAuth } from '../../nodes'
import {
  SSHAccessFields,
  sshAccessInitial,
  sshAccessValidate,
  toNodeAuth,
} from './SSHAccessFields'

export function EditAccessModal({ node, onClose }: { node: Node | null; onClose: () => void }) {
  const save = useSetNodeAuth()
  const form = useForm({
    mode: 'controlled',
    initialValues: sshAccessInitial,
    validate: sshAccessValidate,
  })

  useEffect(() => {
    if (node) {
      form.setValues({ ...sshAccessInitial, username: node.username, auth_method: node.auth_method })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [node?.id])

  const close = () => {
    form.reset()
    onClose()
  }

  return (
    <Modal opened={node !== null} onClose={close} title={`SSH login for ${node?.name ?? ''}`} size="lg">
      {node && (
        <form
          onSubmit={form.onSubmit((v) =>
            save.mutate({ id: node.id, auth: toNodeAuth(v) }, { onSuccess: close }),
          )}
        >
          <Stack>
            {node.auth_method !== 'minikloud_key' && (
              <Alert color="gray" variant="light">
                The stored {node.auth_method === 'password' ? 'password' : 'private key'} is never
                shown. Enter it again to keep using it, or pick another method.
              </Alert>
            )}
            <SSHAccessFields form={form} />
            <Group justify="flex-end">
              <Button variant="default" onClick={close}>
                Cancel
              </Button>
              <Button type="submit" loading={save.isPending}>
                Save and check
              </Button>
            </Group>
          </Stack>
        </form>
      )}
    </Modal>
  )
}
