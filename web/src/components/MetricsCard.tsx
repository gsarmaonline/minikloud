import { Alert, Anchor, Badge, Button, Card, Group, Select, Stack, Text, Title } from '@mantine/core'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'

import { useMetricsHome, useSetMetricsHome } from '../apps'
import { useClusters } from '../clusters'

/** Where minikloud keeps what it measures: the VictoriaMetrics of one cluster. */
export function MetricsCard() {
  const home = useMetricsHome()
  const clusters = useClusters().data ?? []
  const save = useSetMetricsHome()
  const [pick, setPick] = useState<string | null>(null)
  const current = home.data?.cluster_id != null ? String(home.data.cluster_id) : null
  useEffect(() => setPick(current), [current])

  return (
    <Card withBorder padding="lg">
      <Stack>
        <Group justify="space-between">
          <div>
            <Title order={4}>Metrics</Title>
            <Text size="sm" c="dimmed">
              minikloud keeps what it measures about nodes, apps and databases in the VictoriaMetrics of one cluster, and
              the usage charts read from it. Pick a cluster that has VictoriaMetrics turned on in its Platform tab. The
              same cluster&apos;s Grafana can chart it too.
            </Text>
          </div>
          {home.data?.cluster_id != null &&
            (home.data.error ? <Badge color="orange">Not answering</Badge> : <Badge color="teal">Keeping measurements</Badge>)}
        </Group>
        {home.data?.error && (
          <Alert color="orange">
            {home.data.error}
            {home.data.cluster_id != null && (
              <>
                {' '}
                <Anchor component={Link} to={`/clusters/${home.data.cluster_id}?tab=platform`}>
                  Open its Platform tab
                </Anchor>
              </>
            )}
          </Alert>
        )}
        <Group align="flex-end">
          <Select
            label="Cluster"
            placeholder="None: nothing is kept"
            clearable
            w={280}
            value={pick}
            onChange={setPick}
            data={clusters.map((c) => ({ value: String(c.id), label: c.name }))}
          />
          <Button
            disabled={pick === current}
            loading={save.isPending}
            onClick={() => save.mutate(pick === null ? null : Number(pick))}
          >
            Save
          </Button>
        </Group>
      </Stack>
    </Card>
  )
}
