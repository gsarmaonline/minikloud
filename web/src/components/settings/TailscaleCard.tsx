import { Badge, Button, Card, Group, PasswordInput, Stack, Text, Title } from '@mantine/core'
import { useState } from 'react'

import { useSetTailscaleKey, useTailscale } from '../../clusters'

export function TailscaleCard() {
  const status = useTailscale()
  const save = useSetTailscaleKey()
  const [key, setKey] = useState('')
  const configured = status.data?.configured

  return (
    <Card withBorder padding="lg">
      <Stack>
        <Group justify="space-between" align="flex-start">
          <div>
            <Title order={4}>Tailscale</Title>
            <Text size="sm" c="dimmed">
              The auth key new cloud servers join your tailnet with, when you choose that for a cluster. minikloud
              reaches such servers over the tailnet, so the machine it runs on must be on it too, and SSH is closed to
              the internet. Make a <b>reusable</b> and <b>ephemeral</b> key, tagged, with a short expiry (Tailscale admin
              console → Settings → Keys). It is stored sealed and never shown again.
            </Text>
          </div>
          {configured !== undefined && (
            <Badge color={configured ? 'green' : 'gray'} variant="light">
              {configured ? 'key saved' : 'no key'}
            </Badge>
          )}
        </Group>
        <Group align="flex-end">
          <PasswordInput
            style={{ flex: 1 }}
            label={configured ? 'Replace the auth key' : 'Auth key'}
            placeholder="tskey-auth-…"
            value={key}
            onChange={(e) => setKey(e.currentTarget.value)}
          />
          <Button
            disabled={key.trim() === ''}
            loading={save.isPending && save.variables !== null}
            onClick={() => save.mutate(key.trim(), { onSuccess: () => setKey('') })}
          >
            Save
          </Button>
          {configured && (
            <Button
              variant="default"
              color="red"
              loading={save.isPending && save.variables === null}
              onClick={() => {
                if (window.confirm('Remove the Tailscale auth key? Servers already on the tailnet stay there, but new ones cannot join it.')) save.mutate(null)
              }}
            >
              Remove
            </Button>
          )}
        </Group>
      </Stack>
    </Card>
  )
}
