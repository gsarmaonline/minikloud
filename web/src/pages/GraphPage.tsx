import {
  Alert,
  Badge,
  Box,
  Collapse,
  Group,
  Loader,
  Paper,
  ScrollArea,
  SegmentedControl,
  Stack,
  Text,
  UnstyledButton,
  useComputedColorScheme,
} from '@mantine/core'
import { IconChevronDown, IconChevronRight } from '@tabler/icons-react'
import { useQuery } from '@tanstack/react-query'
import { Background, Controls, MiniMap, ReactFlow, type Edge, type OnInit } from '@xyflow/react'
import { useCallback, useMemo, useRef, useState, type ReactNode } from 'react'

import { fetchGraph, fetchRDSAccess, type InventoryResource, type RDSAccess, type RDSAccessor } from '../api'
import { regionColumns, type RegionColumn } from '../board'
import { BoardNodeView } from '../components/BoardNode'
import { HoverName } from '../components/HoverName'
import { StateBadge } from '../components/TypeBadge'
import { useDetail } from '../detail'
import {
  buildFlow,
  clusterKey,
  namespaceKey,
  ec2Key,
  graphDefaultExpanded,
  rdsKey,
  regionKey,
  siblingKeys,
  type BoardNode,
} from '../flowLayout'
import { metaFor } from '../inventoryTypes'

const VIEW_TYPES = ['eks:cluster', 'eks:nodegroup', 'ec2:instance', 'rds:db-instance', 'k8s:namespace', 'k8s:deployment']
const nodeTypes = { board: BoardNodeView }

function ResourceButton({ resource, trailing }: { resource: InventoryResource; trailing?: ReactNode }) {
  const open = useDetail((s) => s.open)
  const { icon: Icon, color } = metaFor(resource.type)
  return (
    <UnstyledButton onClick={() => open(resource.arn)} w="100%">
      <Group gap="xs" wrap="nowrap" justify="space-between">
        <Group gap={6} wrap="nowrap" style={{ minWidth: 0 }}>
          <Icon size={14} color={`var(--mantine-color-${color}-6)`} />
          <HoverName text={resource.name} fw={600} />
        </Group>
        <Group gap={6} wrap="nowrap">
          {trailing}
          <StateBadge state={resource.state} deleted={!!resource.deletedAt} />
        </Group>
      </Group>
    </UnstyledButton>
  )
}

function AccessorRow({ accessor }: { accessor: RDSAccessor }) {
  const open = useDetail((s) => s.open)
  const { label } = metaFor(accessor.type)
  return (
    <UnstyledButton onClick={() => open(accessor.arn)}>
      <Text size="xs">
        <Text span fw={600}>
          {accessor.name}
        </Text>
        <Text span c="dimmed">
          {' '}
          {label}
          {accessor.via.length > 0 ? ` · ${accessor.via.join(', ')}` : ''}
        </Text>
      </Text>
    </UnstyledButton>
  )
}

function Chevron({ open }: { open: boolean }) {
  return open ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />
}

function FlowCanvas({ nodes, edges }: { nodes: BoardNode[]; edges: Edge[] }) {
  const colorScheme = useComputedColorScheme('light')
  const fitted = useRef(false)
  const onInit: OnInit<BoardNode, Edge> = useCallback((instance) => {
    if (fitted.current) return
    fitted.current = true
    void instance.fitView({ padding: 0.15, maxZoom: 1 })
  }, [])

  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={nodeTypes}
      onInit={onInit}
      nodesDraggable={false}
      nodesConnectable={false}
      elementsSelectable
      minZoom={0.15}
      forceColorMode={colorScheme}
      proOptions={{ hideAttribution: true }}
    >
      <Background />
      <Controls showInteractive={false} />
      <MiniMap pannable zoomable />
    </ReactFlow>
  )
}

function RegionList({
  columns,
  accessRows,
  accessPending,
  open,
  reaches,
  onToggle,
}: {
  columns: RegionColumn[]
  accessRows: RDSAccess[]
  accessPending: boolean
  open: ReadonlySet<string>
  reaches: ReadonlySet<string>
  onToggle: (id: string) => void
}) {
  const accessByArn = new Map(accessRows.map((db) => [db.arn, db]))
  return (
    <ScrollArea h="100%" scrollbars="y" offsetScrollbars>
      <Stack p="md" maw={880} mx="auto" gap="sm">
        {columns.map((col) => {
          const regionOpen = open.has(regionKey(col.region))
          const summary = [
            col.clusters.length ? `${col.clusters.length} clusters` : '',
            col.databases.length ? `${col.databases.length} databases` : '',
            col.instances.length ? `${col.instances.length} other EC2` : '',
          ]
            .filter(Boolean)
            .join(' · ')
          return (
            <Paper key={col.region} withBorder>
              <UnstyledButton onClick={() => onToggle(regionKey(col.region))} w="100%" p="sm">
                <Group justify="space-between" wrap="nowrap">
                  <Group gap={6} wrap="nowrap">
                    <Chevron open={regionOpen} />
                    <Text fw={700}>{col.region}</Text>
                  </Group>
                  <Text size="xs" c="dimmed">
                    {summary || 'empty'}
                  </Text>
                </Group>
              </UnstyledButton>
              <Collapse expanded={regionOpen}>
                <Stack gap="sm" pl={28} pr="sm" pb="sm">
                  {col.clusters.map(({ cluster, groups, namespaces }) => {
                    const count = groups.reduce((n, g) => n + g.instances.length, 0)
                    const clusterOpen = open.has(clusterKey(cluster.arn))
                    const canOpen = count > 0 || namespaces.length > 0
                    return (
                      <Paper key={cluster.arn} withBorder p="xs">
                        <Group gap={6} wrap="nowrap">
                          {canOpen && (
                            <UnstyledButton
                              aria-label={clusterOpen ? 'Collapse cluster' : 'Expand cluster'}
                              onClick={() => onToggle(clusterKey(cluster.arn))}
                            >
                              <Chevron open={clusterOpen} />
                            </UnstyledButton>
                          )}
                          <Box style={{ flex: 1, minWidth: 0 }}>
                            <ResourceButton resource={cluster} />
                          </Box>
                        </Group>
                        <Collapse expanded={clusterOpen}>
                          <Stack gap={4} mt={6} pl={28}>
                            {namespaces.map(({ namespace, deployments }) => {
                              const nsOpen = open.has(namespaceKey(namespace.arn))
                              return (
                                <Box key={namespace.arn}>
                                  <Group gap={6} wrap="nowrap">
                                    {deployments.length > 0 && (
                                      <UnstyledButton
                                        aria-label={nsOpen ? 'Collapse namespace' : 'Expand namespace'}
                                        onClick={() => onToggle(namespaceKey(namespace.arn))}
                                      >
                                        <Chevron open={nsOpen} />
                                      </UnstyledButton>
                                    )}
                                    <Box style={{ flex: 1, minWidth: 0 }}>
                                      <ResourceButton
                                        resource={namespace}
                                        trailing={
                                          <Text size="xs" c="dimmed">
                                            {deployments.length === 1 ? '1 deployment' : `${deployments.length} deployments`}
                                          </Text>
                                        }
                                      />
                                    </Box>
                                  </Group>
                                  {nsOpen && (
                                    <Stack gap={2} pl={52} mt={2}>
                                      {deployments.map((dep) => (
                                        <ResourceButton
                                          key={dep.arn}
                                          resource={dep}
                                          trailing={
                                            dep.state ? (
                                              <Text size="xs" c="dimmed">
                                                {dep.state}
                                              </Text>
                                            ) : undefined
                                          }
                                        />
                                      ))}
                                    </Stack>
                                  )}
                                </Box>
                              )
                            })}
                            {groups.map((group) => (
                              <Box key={group.key}>
                                {group.title && (
                                  <Text size="xs" c="dimmed" mb={2}>
                                    {group.title}
                                  </Text>
                                )}
                                <Stack gap={2} pl={group.title ? 28 : 0}>
                                  {group.instances.map((inst) => (
                                    <ResourceButton key={inst.arn} resource={inst} />
                                  ))}
                                </Stack>
                              </Box>
                            ))}
                          </Stack>
                        </Collapse>
                      </Paper>
                    )
                  })}

                  {col.databases.map((db) => {
                    const entry = accessByArn.get(db.arn)
                    const accessors = [...(entry?.accessors ?? [])].sort((a, b) => {
                      if (a.type !== b.type) return a.type === 'eks:cluster' ? -1 : 1
                      return a.name.localeCompare(b.name)
                    })
                    const dbOpen = open.has(rdsKey(db.arn))
                    return (
                      <Paper key={db.arn} withBorder p="xs">
                        <Group gap={6} wrap="nowrap">
                          <UnstyledButton
                            aria-label={dbOpen ? 'Hide access' : 'Show access'}
                            onClick={() => onToggle(rdsKey(db.arn))}
                          >
                            <Chevron open={dbOpen} />
                          </UnstyledButton>
                          <Box style={{ flex: 1, minWidth: 0 }}>
                            <ResourceButton
                              resource={db}
                              trailing={
                                <Text size="xs" c="dimmed">
                                  {entry?.engine ? `${entry.engine} ` : ''}
                                  {entry?.port || ''}
                                  {accessors.length ? ` · ${accessors.length} can reach` : ''}
                                </Text>
                              }
                            />
                          </Box>
                        </Group>
                        {dbOpen && (
                          <Stack gap={2} mt={6} pl={52}>
                            {accessPending && <Loader size="xs" />}
                            {entry && accessors.length === 0 && (
                              <Text size="xs" c="dimmed">
                                No scanned cluster or instance is allowed in.
                              </Text>
                            )}
                            {accessors.map((accessor) => (
                              <AccessorRow key={accessor.arn} accessor={accessor} />
                            ))}
                          </Stack>
                        )}
                      </Paper>
                    )
                  })}

                  <OutsideEC2 column={col} open={open} reaches={reaches} onToggle={onToggle} />
                </Stack>
              </Collapse>
            </Paper>
          )
        })}
      </Stack>
    </ScrollArea>
  )
}

function OutsideEC2({
  column,
  open,
  reaches,
  onToggle,
}: {
  column: RegionColumn
  open: ReadonlySet<string>
  reaches: ReadonlySet<string>
  onToggle: (id: string) => void
}) {
  if (column.instances.length === 0) return null
  const linked = column.instances.filter((inst) => reaches.has(inst.arn))
  const rest = column.instances.filter((inst) => !reaches.has(inst.arn))
  const showRest = rest.length > 0 && (rest.length <= 2 || open.has(ec2Key(column.region)))
  return (
    <Stack gap={4}>
      {linked.map((inst) => (
        <ResourceButton key={inst.arn} resource={inst} />
      ))}
      {rest.length > 0 && rest.length <= 2 && rest.map((inst) => <ResourceButton key={inst.arn} resource={inst} />)}
      {rest.length > 2 && (
        <>
          <UnstyledButton onClick={() => onToggle(ec2Key(column.region))}>
            <Group gap={6}>
              <Chevron open={showRest} />
              <Text size="sm">Other EC2 ({rest.length})</Text>
            </Group>
          </UnstyledButton>
          {showRest && (
            <Stack gap={2} pl={52}>
              {rest.map((inst) => (
                <ResourceButton key={inst.arn} resource={inst} />
              ))}
            </Stack>
          )}
        </>
      )}
    </Stack>
  )
}

export function GraphPage() {
  const [mode, setMode] = useState<'graph' | 'list'>('graph')
  const [expanded, setExpanded] = useState<Set<string> | null>(null)
  const graph = useQuery({
    queryKey: ['graph', 'board'],
    queryFn: () => fetchGraph({ types: VIEW_TYPES }),
  })
  const access = useQuery({
    queryKey: ['rds-access'],
    queryFn: fetchRDSAccess,
  })

  const columns = useMemo(() => (graph.data ? regionColumns(graph.data) : []), [graph.data])
  const accessRows = useMemo(() => access.data?.databases ?? [], [access.data])
  const defaults = useMemo(() => graphDefaultExpanded(columns), [columns])
  const open = expanded ?? defaults
  const toggle = useCallback(
    (id: string) => {
      setExpanded((prev) => {
        const next = new Set(prev ?? defaults)
        if (next.has(id)) {
          next.delete(id)
          return next
        }
        for (const key of siblingKeys(columns, id)) next.delete(key)
        next.add(id)
        return next
      })
    },
    [columns, defaults],
  )
  const flow = useMemo(() => buildFlow(columns, accessRows, open, toggle), [columns, accessRows, open, toggle])
  const reaches = useMemo(() => {
    const set = new Set<string>()
    for (const db of accessRows) {
      for (const accessor of db.accessors) {
        if (accessor.type === 'ec2:instance') set.add(accessor.arn)
      }
    }
    return set
  }, [accessRows])

  return (
    <Stack h="100%" gap={0} style={{ minHeight: 0, minWidth: 0, overflow: 'hidden' }}>
      <Paper p="sm" radius={0} style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
        <Group justify="space-between" wrap="nowrap" gap="sm">
          <Group gap="sm" wrap="nowrap" style={{ minWidth: 0 }}>
            <Text size="sm" truncate>
              EKS by region, RDS and what can reach it, and EC2 outside those clusters.
            </Text>
            {graph.data && <Badge variant="default">{columns.length} regions</Badge>}
          </Group>
          <SegmentedControl
            size="xs"
            value={mode}
            onChange={(value) => setMode(value as 'graph' | 'list')}
            data={[
              { label: 'Graph', value: 'graph' },
              { label: 'List', value: 'list' },
            ]}
          />
        </Group>
      </Paper>

      <Box style={{ flex: 1, minHeight: 0, minWidth: 0, overflow: 'hidden' }}>
        {graph.isPending && (
          <Group justify="center" p="xl">
            <Loader />
          </Group>
        )}
        {graph.error && (
          <Alert color="red" m="md">
            {graph.error.message}
          </Alert>
        )}
        {access.error && (
          <Alert color="red" m="md">
            {access.error.message}
          </Alert>
        )}
        {graph.data && columns.length === 0 && (
          <Text c="dimmed" ta="center" p="xl">
            No clusters, databases, or instances yet. Use Scan now in the header.
          </Text>
        )}
        {columns.length > 0 && mode === 'graph' && <FlowCanvas nodes={flow.nodes} edges={flow.edges} />}
        {columns.length > 0 && mode === 'list' && (
          <RegionList
            columns={columns}
            accessRows={accessRows}
            accessPending={access.isPending}
            open={open}
            reaches={reaches}
            onToggle={toggle}
          />
        )}
      </Box>
    </Stack>
  )
}
