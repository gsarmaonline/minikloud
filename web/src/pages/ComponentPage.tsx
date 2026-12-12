import { Alert, Badge, Button, Card, Group, Loader, Stack, Text, Title } from '@mantine/core'
import { IconArrowLeft, IconExternalLink } from '@tabler/icons-react'
import { Link, useParams } from 'react-router'

import { useComponent, useComponentLogs } from '../apps'
import { PodsView } from '../components/apps/PodsCard'
import { WorkloadTable } from '../components/apps/WorkloadTable'
import { useCluster } from '../clusters'

export function ComponentPage() {
  const params = useParams()
  const clusterId = Number(params.clusterId)
  const name = params.name ?? ''
  const cluster = useCluster(clusterId)
  const c = useComponent(clusterId, name)
  const d = c.data
  const healthy = d && d.workloads.length > 0 && d.workloads.every((w) => w.kind === 'CronJob' || w.ready >= w.desired)

  return (
    <Stack>
      <Button component={Link} to={`/clusters/${clusterId}?tab=platform`} variant="subtle" size="compact-sm" leftSection={<IconArrowLeft size={14} />} w="fit-content">
        Cluster platform
      </Button>

      {c.isPending && <Loader />}
      {c.isError && <Alert color="red">{c.error.message}</Alert>}

      {d && (
        <>
          <Group justify="space-between" align="flex-start">
            <div>
              <Group gap="xs">
                <Title order={2}>{d.title}</Title>
                {d.workloads.length > 0 && (
                  <Badge color={healthy ? 'green' : 'red'} variant="light">
                    {healthy ? 'Healthy' : 'Not ready'}
                  </Badge>
                )}
              </Group>
              <Text c="dimmed">{d.description}</Text>
              <Text size="sm" c="dimmed" mt={4}>
                on {cluster.data?.name ?? `cluster ${clusterId}`} · version <Text span ff="monospace" inherit>{d.installed}</Text> · namespace{' '}
                <Text span ff="monospace" inherit>
                  {d.namespace}
                </Text>
              </Text>
            </div>
            {d.portal_url && (
              <Button
                component="a"
                href={d.portal_url}
                target="_blank"
                rel="noopener"
                rightSection={<IconExternalLink size={16} />}
              >
                Open {d.title}
              </Button>
            )}
          </Group>

          {d.portal_url && (
            <Text size="sm" c="dimmed">
              minikloud signs you in, so there is no login page. {d.title} is not exposed outside the cluster.
            </Text>
          )}
          {d.error && <Alert color="orange">Could not read the cluster: {d.error}</Alert>}

          {d.workloads.length > 0 && (
            <Card withBorder padding={0}>
              <Text fw={600} p="md" pb={0}>
                Workloads
              </Text>
              <WorkloadTable workloads={d.workloads} />
            </Card>
          )}
          <PodsView
            empty={`No pods in the ${d.namespace} namespace.`}
            source={{
              pods: d.pods,
              error: undefined,
              fetching: c.isFetching,
              useLogs: (req, follow) => useComponentLogs(clusterId, name, req, follow),
            }}
          />
        </>
      )}
    </Stack>
  )
}
