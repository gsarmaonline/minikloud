import { ActionIcon, Code, CopyButton, Group, Stack, Text, Tooltip } from '@mantine/core'
import { IconCheck, IconCopy } from '@tabler/icons-react'

import { useSSHKey } from '../../nodes'

function Copyable({ value }: { value: string }) {
  return (
    <Group gap={4} wrap="nowrap" align="flex-start">
      <Code block style={{ flex: 1, wordBreak: 'break-all', whiteSpace: 'pre-wrap' }}>
        {value}
      </Code>
      <CopyButton value={value} timeout={1500}>
        {({ copied, copy }) => (
          <Tooltip label={copied ? 'Copied' : 'Copy'} withArrow>
            <ActionIcon variant="subtle" color={copied ? 'teal' : 'gray'} onClick={copy}>
              {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
            </ActionIcon>
          </Tooltip>
        )}
      </CopyButton>
    </Group>
  )
}

export function SSHKeyInstructions() {
  const { data } = useSSHKey()
  if (!data) return null
  const command = `mkdir -p ~/.ssh && chmod 700 ~/.ssh && echo '${data.public_key}' >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys`

  return (
    <Stack gap="xs">
      <Text size="sm">
        Run this on the machine, as the user minikloud will log in as:
      </Text>
      <Copyable value={command} />
      <Text size="xs" c="dimmed">
        minikloud key fingerprint: {data.fingerprint}
      </Text>
    </Stack>
  )
}
