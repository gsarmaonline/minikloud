import { Alert, Button, Group, Stack, Text, TextInput } from '@mantine/core'
import { modals } from '@mantine/modals'
import { useState, type ReactNode } from 'react'

import type { App } from '../../api'

type Options = {
  title: string
  children: ReactNode
  label: string
  color?: string
  /** confirm is the app's name when its environment is protected, to send with the request. */
  onConfirm: (confirm?: string) => void
}

/**
 * confirmApp asks before an action on an app. For an app in a protected
 * environment it also makes the user type the app's name, and passes it on
 * for the server to check.
 */
export function confirmApp(app: App, o: Options) {
  if (!app.protected) {
    modals.openConfirmModal({
      title: o.title,
      children: o.children,
      labels: { confirm: o.label, cancel: 'Cancel' },
      confirmProps: o.color ? { color: o.color } : undefined,
      onConfirm: () => o.onConfirm(),
    })
    return
  }
  const id = modals.open({
    title: o.title,
    children: (
      <TypedConfirm
        app={app}
        label={o.label}
        color={o.color}
        onCancel={() => modals.close(id)}
        onConfirm={() => {
          modals.close(id)
          o.onConfirm(app.name)
        }}
      >
        {o.children}
      </TypedConfirm>
    ),
  })
}

function TypedConfirm({
  app,
  label,
  color,
  children,
  onCancel,
  onConfirm,
}: {
  app: App
  label: string
  color?: string
  children: ReactNode
  onCancel: () => void
  onConfirm: () => void
}) {
  const [typed, setTyped] = useState('')
  return (
    <Stack>
      <Alert color="orange" title={`${app.environment} is a protected environment`}>
        <Text size="sm">This changes a live app. Type its name to go on.</Text>
      </Alert>
      {children}
      <TextInput
        label={`Type ${app.name}`}
        value={typed}
        onChange={(e) => setTyped(e.currentTarget.value)}
        data-autofocus
      />
      <Group justify="flex-end">
        <Button variant="default" onClick={onCancel}>
          Cancel
        </Button>
        <Button color={color} disabled={typed !== app.name} onClick={onConfirm}>
          {label}
        </Button>
      </Group>
    </Stack>
  )
}
