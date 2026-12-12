import { Anchor, Badge, Card, Group, Text } from '@mantine/core'
import { IconServer2 } from '@tabler/icons-react'
import { Link } from 'react-router'

import type { App } from '../../api'
import { useClusters } from '../../clusters'

/** The cluster an app runs in: where it is, and a way to it. */
export function ClusterCard({ app }: { app: App }) {
  const cluster = useClusters().data?.find((c) => c.id === app.cluster_id)

  return (
    <Card withBorder padding="sm">
      <Group gap="md" wrap="nowrap">
        <IconServer2 size={20} />
        <div style={{ flex: 1 }}>
          <Text size="xs" c="dimmed">
            Cluster
          </Text>
          <Anchor component={Link} to={`/clusters/${app.cluster_id}`} fw={600}>
            {app.cluster_name}
          </Anchor>
        </div>
        {cluster && (
          <Group gap="xs">
            <Badge variant="light">{cluster.kind === 'k3s' ? 'k3s' : 'kubeconfig'}</Badge>
            {cluster.kind === 'k3s' && (
              <Text size="sm" c="dimmed">
                {cluster.node_count} {cluster.node_count === 1 ? 'node' : 'nodes'}
              </Text>
            )}
          </Group>
        )}
        <Text size="sm" c="dimmed">
          namespace <code>app-{app.name}</code>
        </Text>
      </Group>
    </Card>
  )
}
