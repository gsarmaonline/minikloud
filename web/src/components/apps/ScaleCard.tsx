import { Button, Card, Group, NumberInput, SegmentedControl, Table, Text } from '@mantine/core'
import { useState } from 'react'

import type { App } from '../../api'
import { useScaleApp } from '../../apps'
import { confirmApp } from './confirm'

const SIZES = [
  { value: 'small', label: 'small' },
  { value: 'medium', label: 'medium' },
  { value: 'large', label: 'large' },
]
const SIZE_HELP = 'small: 0.5 CPU, 512 MB · medium: 1 CPU, 1 GB · large: 2 CPU, 2 GB, for each replica'

type Edit = { replicas: number; size: string }

/** ScaleCard sets how many replicas each process runs, and how big each one is. */
export function ScaleCard({ app, onDeploying }: { app: App; onDeploying: (jobId: number) => void }) {
  const scale = useScaleApp(app.id)
  const [edits, setEdits] = useState<Record<string, Edit>>({})
  const services = app.services ?? []
  if (services.length === 0) return null

  const deployed = app.status !== 'draft'
  const deploying = app.status === 'deploying'
  const current = (name: string): Edit => {
    const s = services.find((x) => x.name === name)!
    return edits[name] ?? { replicas: s.replicas, size: s.size }
  }
  const changed = services.filter((s) => {
    const e = edits[s.name]
    return e && (e.replicas !== s.replicas || e.size !== s.size)
  })

  const apply = (deploy: boolean) => {
    const body = Object.fromEntries(changed.map((s) => [s.name, edits[s.name]]))
    const run = (confirm?: string) =>
      scale.mutate(
        { services: body, deploy, base: app.git_commit, confirm },
        {
          onSuccess: (r) => {
            setEdits({})
            if (r.job) onDeploying(r.job.id)
          },
        },
      )
    if (!deploy) return run(app.protected ? app.name : undefined)
    confirmApp(app, {
      title: `Scale ${app.name} and deploy?`,
      children: (
        <Text size="sm">
          {changed.map((s) => `${s.name}: ${s.replicas} → ${edits[s.name].replicas}`).join(', ') || 'No change'}. The
          change is saved in the spec, and the app is deployed to apply it.
        </Text>
      ),
      label: 'Scale',
      onConfirm: run,
    })
  }

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <div>
          <Text fw={600}>Scale</Text>
          <Text size="xs" c="dimmed">
            {SIZE_HELP}
            {app.environment ? `. Only ${app.environment} changes; the other environments keep their own.` : ''}
          </Text>
        </div>
      </Group>
      <Table verticalSpacing="sm" horizontalSpacing="md">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Process</Table.Th>
            <Table.Th>Replicas</Table.Th>
            <Table.Th>Size</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {services.map((s) => {
            const e = current(s.name)
            return (
              <Table.Tr key={s.name}>
                <Table.Td>
                  <Text size="sm" fw={500}>
                    {s.name}
                  </Text>
                  {s.scheduled && (
                    <Text size="xs" c="dimmed">
                      scheduled: one at a time
                    </Text>
                  )}
                </Table.Td>
                <Table.Td>
                  <NumberInput
                    aria-label={`Replicas of ${s.name}`}
                    w={90}
                    min={1}
                    max={100}
                    allowDecimal={false}
                    allowNegative={false}
                    clampBehavior="strict"
                    disabled={s.scheduled || deploying}
                    value={e.replicas}
                    onChange={(v) => setEdits({ ...edits, [s.name]: { ...e, replicas: typeof v === 'number' ? v : 1 } })}
                  />
                </Table.Td>
                <Table.Td>
                  <SegmentedControl
                    size="xs"
                    data={SIZES}
                    disabled={deploying}
                    value={e.size}
                    onChange={(v) => setEdits({ ...edits, [s.name]: { ...e, size: v } })}
                  />
                </Table.Td>
              </Table.Tr>
            )
          })}
        </Table.Tbody>
      </Table>
      <Group p="md" justify="flex-end">
        <Button variant="default" disabled={changed.length === 0} onClick={() => setEdits({})}>
          Discard
        </Button>
        {deployed && (
          <Button variant="default" disabled={changed.length === 0 || deploying} loading={scale.isPending} onClick={() => apply(false)}>
            Save only
          </Button>
        )}
        <Button disabled={changed.length === 0 || deploying || !!app.problem} loading={scale.isPending} onClick={() => apply(deployed)}>
          {deployed ? 'Scale and deploy' : 'Save'}
        </Button>
      </Group>
    </Card>
  )
}
