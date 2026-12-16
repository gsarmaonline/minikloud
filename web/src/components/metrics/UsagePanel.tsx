import { Alert, Anchor, Card, Group, Loader, SegmentedControl, SimpleGrid, Stack, Text } from '@mantine/core'
import { useState } from 'react'
import { Link } from 'react-router'

import type { Metrics, MetricsRange } from '../../api'
import { useMetrics } from '../../apps'
import { formatBytes } from '../../format'
import { Chart, type Line } from './Chart'

export type Unit = 'percent' | 'bytes' | 'bytesPerSecond' | 'number' | 'millicores'

export type ChartSpec = {
  title: string
  unit: Unit
  /** The measures drawn, by name, and what each is called on the chart. */
  metrics: { metric: string; name: string }[]
}

const COLORS = ['blue', 'teal', 'grape', 'orange', 'pink', 'cyan', 'lime'].map((c) => `var(--mantine-color-${c}-6)`)

export const formats: Record<Unit, (v: number) => string> = {
  percent: (v) => `${v < 10 ? v.toFixed(1) : Math.round(v)}%`,
  bytes: (v) => formatBytes(v),
  bytesPerSecond: (v) => `${formatBytes(v)}/s`,
  number: (v) => (v < 10 ? v.toFixed(2) : String(Math.round(v))),
  millicores: (v) => (v >= 1000 ? `${(v / 1000).toFixed(1)} cores` : `${Math.round(v)}m`),
}

const RANGES: { value: MetricsRange; label: string }[] = [
  { value: '1h', label: '1 hour' },
  { value: '6h', label: '6 hours' },
  { value: '24h', label: '24 hours' },
  { value: '7d', label: '7 days' },
  { value: '14d', label: '14 days' },
]

/** Charts of what was measured for one thing, with a choice of time span. */
export function UsagePanel({ subject, charts }: { subject: string; charts: ChartSpec[] }) {
  const [range, setRange] = useState<MetricsRange>('24h')
  const { data, isPending, error } = useMetrics(subject, range)

  return (
    <Stack gap="md">
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          Measured every minute and kept in VictoriaMetrics. A gap is a time the machine could not be reached.
        </Text>
        <SegmentedControl size="xs" value={range} onChange={(v) => setRange(v as MetricsRange)} data={RANGES} />
      </Group>
      {isPending && <Loader />}
      {error && <Alert color="red">{error.message}</Alert>}
      {data?.error && (
        <Alert color={data.no_home ? 'blue' : 'orange'} title={data.no_home ? 'Measurements are not kept yet' : 'Could not read the measurements'}>
          {data.error}{' '}
          <Anchor component={Link} to="/settings/metrics">
            Open Settings → Metrics
          </Anchor>
        </Alert>
      )}
      {data && !data.error && <Since data={data} />}
      {data && !data.error && (
        <SimpleGrid cols={{ base: 1, lg: 2 }}>
          {charts.map((c) => {
            const lines: Line[] = []
            for (const m of c.metrics) {
              const found = data.series.filter((s) => s.metric === m.metric)
              for (const s of found) {
                const multi = found.length > 1
                lines.push({
                  name: [m.name, multi ? s.label : ''].filter(Boolean).join(' · '),
                  color: COLORS[lines.length % COLORS.length],
                  points: s.points,
                })
              }
            }
            const last = lines.map((l) => l.points[l.points.length - 1]?.v)
            return (
              <Card withBorder key={c.title} padding="md">
                <Group justify="space-between" mb={4}>
                  <Text fw={600}>{c.title}</Text>
                  <Group gap="md">
                    {lines.map((l, i) => (
                      <Text key={l.name} size="xs" c="dimmed">
                        <span style={{ color: l.color }}>●</span> {l.name}
                        {last[i] !== undefined && <b style={{ color: 'var(--mantine-color-text)' }}> {formats[c.unit](last[i]!)}</b>}
                      </Text>
                    ))}
                  </Group>
                </Group>
                <Chart lines={lines} from={data.from} to={data.to} step={data.step} format={formats[c.unit]} max={c.unit === 'percent' ? 100 : undefined} />
              </Card>
            )
          })}
        </SimpleGrid>
      )}
    </Stack>
  )
}

/** Says so when the measurements start part way into the span, so a short line is not taken for a broken chart. */
function Since({ data }: { data: Metrics }) {
  const first = Math.min(...data.series.flatMap((s) => s.points.map((p) => p.t)))
  if (!Number.isFinite(first)) {
    return <Text size="sm" c="dimmed">Nothing has been measured yet. The first values arrive within a minute or two.</Text>
  }
  if (first - data.from < (data.to - data.from) * 0.1) return null
  return (
    <Text size="sm" c="dimmed">
      Measured since {new Date(first * 1000).toLocaleString()}. Earlier times have no values.
    </Text>
  )
}

export const APP_CHARTS: ChartSpec[] = [
  { title: 'CPU', unit: 'millicores', metrics: [{ metric: 'cpu', name: 'all processes' }] },
  { title: 'Memory', unit: 'bytes', metrics: [{ metric: 'mem', name: 'all processes' }] },
  { title: 'Pods', unit: 'number', metrics: [{ metric: 'pods', name: 'running' }, { metric: 'ready', name: 'ready' }] },
  { title: 'Restarts', unit: 'number', metrics: [{ metric: 'restarts', name: 'restarts' }] },
]

export const DATA_CHARTS: ChartSpec[] = [
  { title: 'CPU', unit: 'millicores', metrics: [{ metric: 'cpu', name: 'cpu' }] },
  { title: 'Memory', unit: 'bytes', metrics: [{ metric: 'mem', name: 'memory' }] },
  { title: 'Restarts', unit: 'number', metrics: [{ metric: 'restarts', name: 'restarts' }] },
]

export const NODE_CHARTS: ChartSpec[] = [
  { title: 'CPU', unit: 'percent', metrics: [{ metric: 'cpu', name: 'busy' }] },
  { title: 'Memory', unit: 'percent', metrics: [{ metric: 'mem', name: 'used' }] },
  { title: 'Disk', unit: 'percent', metrics: [{ metric: 'disk', name: 'used' }] },
  { title: 'Network', unit: 'bytesPerSecond', metrics: [{ metric: 'net_rx', name: 'in' }, { metric: 'net_tx', name: 'out' }] },
  { title: 'Load average', unit: 'number', metrics: [{ metric: 'load', name: '1 min' }] },
]
