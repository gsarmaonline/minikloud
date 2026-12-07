import { Alert, Code, Drawer, Group, SimpleGrid, Stack, Text, Title } from '@mantine/core'

import type { Node } from '../../api'
import { formatDisk, formatMemory, formatRelative, formatUptime } from '../../format'
import { NodeStatusBadge } from './NodeStatusBadge'

function Field({ label, value }: { label: string; value?: string | number | null }) {
  return (
    <div>
      <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
        {label}
      </Text>
      <Text size="sm">{value || '—'}</Text>
    </div>
  )
}

export function NodeDrawer({ node, onClose }: { node: Node | null; onClose: () => void }) {
  return (
    <Drawer opened={node !== null} onClose={onClose} position="right" size="md" title="Node">
      {node && (
        <Stack>
          <Group justify="space-between">
            <Title order={3}>{node.name}</Title>
            <NodeStatusBadge node={node} />
          </Group>
          {node.last_error && (
            <Alert color="red" title="Last check failed">
              {node.last_error}
            </Alert>
          )}
          {node.warnings.length > 0 && (
            <Alert color="orange" title="Check this node">
              {node.warnings.map((w) => (
                <Text size="sm" key={w}>
                  {w}
                </Text>
              ))}
            </Alert>
          )}
          <SimpleGrid cols={2}>
            <Field label="Address" value={`${node.username}@${node.host}:${node.port}`} />
            <Field label="Last checked" value={formatRelative(node.last_checked_at)} />
            <Field
              label="SSH login"
              value={
                { minikloud_key: 'minikloud key', password: 'Password (encrypted)', private_key: 'Private key (encrypted)' }[
                  node.auth_method
                ]
              }
            />
            <Field label="Hostname" value={node.facts.hostname} />
            <Field label="OS" value={node.facts.os} />
            <Field label="Kernel" value={node.facts.kernel} />
            <Field label="Architecture" value={node.facts.arch} />
            <Field label="CPUs" value={node.facts.cpus} />
            <Field label="Memory" value={formatMemory(node.facts.memory_mb)} />
            <Field label="Disk" value={formatDisk(node.facts.disk_free_mb, node.facts.disk_total_mb)} />
            <Field label="Uptime" value={formatUptime(node.facts.uptime_s)} />
            <Field label="Added" value={new Date(node.created_at).toLocaleString()} />
          </SimpleGrid>
          <div>
            <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
              Host key fingerprint
            </Text>
            {node.host_key_fingerprint ? (
              <Code>{node.host_key_fingerprint}</Code>
            ) : (
              <Text size="sm">Not recorded yet. It is saved on the first successful connection.</Text>
            )}
          </div>
        </Stack>
      )}
    </Drawer>
  )
}
