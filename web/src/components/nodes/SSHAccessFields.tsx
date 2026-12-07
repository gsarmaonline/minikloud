import {
  Checkbox,
  PasswordInput,
  SegmentedControl,
  Stack,
  Text,
  Textarea,
  TextInput,
} from '@mantine/core'
import type { UseFormReturnType } from '@mantine/form'

import type { AuthMethod } from '../../api'
import { SSHKeyInstructions } from './SSHKeyInstructions'

export type SSHAccessValues = {
  username: string
  auth_method: AuthMethod
  password: string
  private_key: string
  passphrase: string
  use_install_password: boolean
  install_password: string
}

export const sshAccessInitial: SSHAccessValues = {
  username: 'root',
  auth_method: 'minikloud_key',
  password: '',
  private_key: '',
  passphrase: '',
  use_install_password: false,
  install_password: '',
}

export const sshAccessValidate = {
  username: (v: string) => (v.trim() ? null : 'Enter the SSH user'),
  password: (v: string, all: SSHAccessValues) =>
    all.auth_method === 'password' && !v ? 'Enter the SSH password' : null,
  private_key: (v: string, all: SSHAccessValues) => {
    if (all.auth_method !== 'private_key') return null
    const key = v.trim()
    if (!key) return 'Paste the private key'
    if (key.startsWith('ssh-') || key.startsWith('ecdsa-'))
      return 'That is a public key; paste the private key'
    if (!key.startsWith('-----BEGIN')) return 'A private key starts with -----BEGIN'
    return null
  },
  install_password: (v: string, all: SSHAccessValues) =>
    all.auth_method === 'minikloud_key' && all.use_install_password && !v
      ? 'Enter the SSH password'
      : null,
}

/** Converts form values into the API's write-only auth payload. */
export function toNodeAuth(v: SSHAccessValues) {
  const base = { username: v.username.trim(), auth_method: v.auth_method }
  switch (v.auth_method) {
    case 'password':
      return { ...base, password: v.password }
    case 'private_key':
      return { ...base, private_key: v.private_key, passphrase: v.passphrase || undefined }
    default:
      return {
        ...base,
        install_password: v.use_install_password ? v.install_password : undefined,
      }
  }
}

// Any controlled form whose values include the SSH access fields.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Form = UseFormReturnType<any>

export function SSHAccessFields({ form }: { form: Form }) {
  // The form must be in controlled mode so these re-render on change.
  const method = form.values.auth_method as AuthMethod
  const useInstall = form.values.use_install_password as boolean

  return (
    <Stack gap="sm">
      <TextInput label="SSH user" key={form.key('username')} {...form.getInputProps('username')} />

      <Stack gap={6}>
        <Text size="sm" fw={500}>
          Log in with
        </Text>
        <SegmentedControl
          key={form.key('auth_method')}
          {...form.getInputProps('auth_method')}
          data={[
            { value: 'minikloud_key', label: 'minikloud key' },
            { value: 'password', label: 'Password' },
            { value: 'private_key', label: 'Private key' },
          ]}
        />
      </Stack>

      {method === 'minikloud_key' && (
        <Stack gap="xs">
          <Text size="xs" c="dimmed">
            Recommended. minikloud uses its own key, and stores no secret for this node.
          </Text>
          <Checkbox
            label="Use the SSH password once to install the key for me"
            key={form.key('use_install_password')}
            {...form.getInputProps('use_install_password', { type: 'checkbox' })}
          />
          {useInstall ? (
            <Stack gap={4}>
              <PasswordInput
                label="SSH password"
                autoComplete="off"
                key={form.key('install_password')}
                {...form.getInputProps('install_password')}
              />
              <Text size="xs" c="dimmed">
                Used once to add the minikloud key to ~/.ssh/authorized_keys. Not stored.
              </Text>
            </Stack>
          ) : (
            <SSHKeyInstructions />
          )}
        </Stack>
      )}

      {method === 'password' && (
        <Stack gap={4}>
          <PasswordInput
            label="SSH password"
            autoComplete="off"
            key={form.key('password')}
            {...form.getInputProps('password')}
          />
          <Text size="xs" c="dimmed">
            Stored encrypted. minikloud also uses it for sudo when the user is not root.
          </Text>
        </Stack>
      )}

      {method === 'private_key' && (
        <Stack gap={4}>
          <Textarea
            label="Private key"
            placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
            autosize
            minRows={4}
            maxRows={8}
            styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)', fontSize: 12 } }}
            key={form.key('private_key')}
            {...form.getInputProps('private_key')}
          />
          <PasswordInput
            label="Passphrase"
            description="Only if the key is encrypted"
            autoComplete="off"
            key={form.key('passphrase')}
            {...form.getInputProps('passphrase')}
          />
          <Text size="xs" c="dimmed">
            Stored encrypted. The user needs passwordless sudo, or must be root, to install k3s.
          </Text>
        </Stack>
      )}
    </Stack>
  )
}
