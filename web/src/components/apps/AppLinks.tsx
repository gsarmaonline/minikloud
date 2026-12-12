import { Button, CopyButton, Group, Tooltip, ActionIcon } from '@mantine/core'
import { IconCheck, IconCopy, IconExternalLink, IconWorld, IconLock } from '@tabler/icons-react'

/** Where the app answers: the address without its scheme, a lock when it is HTTPS, opening in a new tab. */
export function AppLinks({ urls }: { urls: string[] }) {
  return (
    <Group gap="xs">
      {urls.map((u) => {
        const secure = u.startsWith('https://')
        const host = u.replace(/^https?:\/\//, '').replace(/\/$/, '')
        return (
          <Group key={u} gap={2} wrap="nowrap">
            <Button
              component="a"
              href={u}
              target="_blank"
              rel="noreferrer"
              size="compact-md"
              variant="light"
              radius="xl"
              leftSection={secure ? <IconLock size={14} /> : <IconWorld size={14} />}
              rightSection={<IconExternalLink size={14} />}
              styles={{ label: { fontWeight: 500 } }}
            >
              {host}
            </Button>
            <CopyButton value={u} timeout={1500}>
              {({ copied, copy }) => (
                <Tooltip label={copied ? 'Copied' : 'Copy address'} withArrow>
                  <ActionIcon variant="subtle" color={copied ? 'teal' : 'gray'} onClick={copy} aria-label="Copy address">
                    {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                  </ActionIcon>
                </Tooltip>
              )}
            </CopyButton>
          </Group>
        )
      })}
    </Group>
  )
}
