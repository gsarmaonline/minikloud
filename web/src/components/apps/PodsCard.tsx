import { Alert, Badge, Button, Card, Code, Group, Loader, Modal, ScrollArea, Select, Stack, Switch, Table, Text } from '@mantine/core'
import { IconFileText } from '@tabler/icons-react'
import type { UseQueryResult } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'

import type { Pod } from '../../api'
import { useAppLogs, useAppPods } from '../../apps'
import { formatCpu, formatMemoryBytes, formatRelative } from '../../format'

function podBadge(p: Pod) {
  if (p.reason) {
    return (
      <Badge color="red" variant="light">
        {p.reason}
      </Badge>
    )
  }
  if (p.phase === 'Succeeded') {
    return (
      <Badge color="gray" variant="light">
        completed
      </Badge>
    )
  }
  return (
    <Badge color={p.ready ? 'green' : p.phase === 'Running' ? 'yellow' : 'gray'} variant="light">
      {p.ready ? 'ready' : p.phase.toLowerCase()}
    </Badge>
  )
}

export type LogRequest = { pod: string; container: string; tail: number; previous: boolean }

/** Where a list of pods comes from: an app's namespace, or a platform component's. */
export type PodSource = {
  pods: Pod[] | undefined
  error?: string
  fetching: boolean
  /** A hook that reads the logs of one container. */
  useLogs: (req: LogRequest | null, follow: boolean) => UseQueryResult<{ log: string }>
}

export function PodsCard({ appId }: { appId: number }) {
  const pods = useAppPods(appId, true)
  return (
    <PodsView
      empty="No pods in this app's namespace."
      source={{
        pods: pods.data?.pods,
        error: pods.data?.error,
        fetching: pods.isFetching,
        useLogs: (req, follow) => useAppLogs(appId, req, follow),
      }}
    />
  )
}

export function PodsView({ source, empty }: { source: PodSource; empty: string }) {
  const [open, setOpen] = useState<Pod | null>(null)
  const list = source.pods ?? []

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <div>
          <Text fw={600}>Pods</Text>
          <Text size="xs" c="dimmed">
            CPU and memory come from the cluster's metrics server and lag by about a minute.
          </Text>
        </div>
        {source.fetching && <Loader size="xs" />}
      </Group>
      {source.error && (
        <Alert color="orange" mx="md" mb="md">
          Could not read the pods: {source.error}
        </Alert>
      )}
      {list.length > 0 && (
        <Table.ScrollContainer minWidth={640}>
          <Table verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Pod</Table.Th>
                <Table.Th>State</Table.Th>
                <Table.Th>Restarts</Table.Th>
                <Table.Th>CPU</Table.Th>
                <Table.Th>Memory</Table.Th>
                <Table.Th>Started</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {list.map((p) => (
                <Table.Tr key={p.name}>
                  <Table.Td>
                    <Text size="sm" fw={500}>
                      {p.process || p.name}
                    </Text>
                    <Text size="xs" c="dimmed" ff="monospace">
                      {p.name}
                      {p.node ? ` · ${p.node}` : ''}
                    </Text>
                  </Table.Td>
                  <Table.Td>{podBadge(p)}</Table.Td>
                  <Table.Td>
                    <Text size="sm" c={p.restarts > 3 ? 'red' : undefined}>
                      {p.restarts}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm">{formatCpu(p.milli_cpu)}</Text>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm">{formatMemoryBytes(p.memory_bytes)}</Text>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {p.started_at ? formatRelative(p.started_at) : '–'}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    <Button size="xs" variant="default" leftSection={<IconFileText size={14} />} onClick={() => setOpen(p)}>
                      Logs
                    </Button>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
      {source.pods && !source.error && list.length === 0 && (
        <Text size="sm" c="dimmed" px="md" pb="md">
          {empty}
        </Text>
      )}
      <LogModal useLogs={source.useLogs} pod={open} onClose={() => setOpen(null)} />
    </Card>
  )
}

function LogModal({ useLogs, pod, onClose }: { useLogs: PodSource['useLogs']; pod: Pod | null; onClose: () => void }) {
  const [container, setContainer] = useState<string | null>(null)
  const [tail, setTail] = useState('200')
  const [previous, setPrevious] = useState(false)
  const [follow, setFollow] = useState(true)
  const viewport = useRef<HTMLDivElement>(null)

  // A new pod starts from its first container, its current run, following.
  useEffect(() => {
    setContainer(null)
    setPrevious(false)
    setFollow(true)
  }, [pod?.name])

  const chosen = container ?? pod?.containers[0] ?? ''
  const req = pod ? { pod: pod.name, container: chosen, tail: Number(tail), previous } : null
  const logs = useLogs(req, follow && !previous)

  useEffect(() => {
    viewport.current?.scrollTo({ top: viewport.current.scrollHeight })
  }, [logs.data?.log])

  return (
    <Modal opened={pod !== null} onClose={onClose} size="xl" title={<Text fw={600}>Logs of {pod?.process || pod?.name}</Text>}>
      <Stack>
        <Group align="flex-end">
          {pod && pod.containers.length > 1 && (
            <Select label="Container" data={pod.containers} value={chosen} onChange={setContainer} allowDeselect={false} w={180} />
          )}
          <Select
            label="Lines"
            data={['100', '200', '500', '1000', '2000']}
            value={tail}
            onChange={(v) => v && setTail(v)}
            allowDeselect={false}
            w={100}
          />
          <Switch label="Before the last restart" checked={previous} onChange={(e) => setPrevious(e.currentTarget.checked)} />
          <Switch label="Follow" checked={follow && !previous} disabled={previous} onChange={(e) => setFollow(e.currentTarget.checked)} />
          {logs.isFetching && <Loader size="xs" />}
        </Group>
        {logs.isError && <Alert color="red">{logs.error.message}</Alert>}
        <ScrollArea h={420} viewportRef={viewport} type="auto">
          <Code block style={{ whiteSpace: 'pre-wrap', minHeight: 420, fontSize: 12 }}>
            {logs.data ? logs.data.log || 'No output.' : 'Loading…'}
          </Code>
        </ScrollArea>
      </Stack>
    </Modal>
  )
}
