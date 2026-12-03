import dagre from '@dagrejs/dagre'
import {
  Alert,
  Badge,
  Box,
  Chip,
  Group,
  Loader,
  Paper,
  Select,
  Stack,
  Text,
  useComputedColorScheme,
} from '@mantine/core'
import { useQuery } from '@tanstack/react-query'
import {
  Background,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  type Edge,
  type NodeTypes,
} from '@xyflow/react'
import { useEffect, useMemo, useState } from 'react'

import { fetchGraph, fetchStats, type InventoryGraph } from '../api'
import {
  InventoryNodeView,
  NODE_HEIGHT,
  NODE_WIDTH,
  type InventoryNode,
} from '../components/InventoryNodeView'
import { useDetail } from '../detail'
import { metaFor } from '../inventoryTypes'

const nodeTypes: NodeTypes = { inventory: InventoryNodeView }

// Above this many nodes the layout gets slow and unreadable.
const MAX_NODES = 600

// Security groups link to almost everything, so they start hidden.
const HIDDEN_BY_DEFAULT = new Set(['ec2:security-group'])

const edgeStyle: Record<string, React.CSSProperties> = {
  'uses-security-group': { strokeDasharray: '4 4' },
  'member-of': { strokeWidth: 2 },
}

// layout positions nodes top-down with dagre. Edges point from dependent to
// dependency (instance -> subnet -> vpc), so they are reversed for ranking to
// put containers like VPCs at the top.
function layout(graph: InventoryGraph): { nodes: InventoryNode[]; edges: Edge[] } {
  const g = new dagre.graphlib.Graph()
  g.setGraph({ rankdir: 'TB', nodesep: 30, ranksep: 80, marginx: 20, marginy: 20 })
  g.setDefaultEdgeLabel(() => ({}))
  for (const n of graph.nodes) {
    g.setNode(n.arn, { width: NODE_WIDTH, height: NODE_HEIGHT })
  }
  for (const e of graph.edges) {
    g.setEdge(e.target, e.source)
  }
  dagre.layout(g)

  const nodes: InventoryNode[] = graph.nodes.map((r) => {
    const { x, y } = g.node(r.arn)
    return {
      id: r.arn,
      type: 'inventory',
      position: { x: x - NODE_WIDTH / 2, y: y - NODE_HEIGHT / 2 },
      data: { resource: r },
    }
  })
  const edges: Edge[] = graph.edges.map((e) => ({
    id: `${e.source}|${e.kind}|${e.target}`,
    // Draw from dependency (above) down to dependent.
    source: e.target,
    target: e.source,
    style: edgeStyle[e.kind],
  }))
  return { nodes, edges }
}

function GraphCanvas({ graph }: { graph: InventoryGraph }) {
  const colorScheme = useComputedColorScheme('light')
  const openDetail = useDetail((s) => s.open)
  const { fitView } = useReactFlow()
  const { nodes, edges } = useMemo(() => layout(graph), [graph])

  useEffect(() => {
    void fitView({ padding: 0.1 })
  }, [nodes, fitView])

  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={nodeTypes}
      onNodeClick={(_, node) => openDetail(node.id)}
      nodesConnectable={false}
      forceColorMode={colorScheme}
      minZoom={0.05}
      fitView
    >
      <Background />
      <Controls showInteractive={false} />
      <MiniMap pannable zoomable />
    </ReactFlow>
  )
}

export function GraphPage() {
  const stats = useQuery({ queryKey: ['stats'], queryFn: fetchStats })
  const [region, setRegion] = useState<string | null>(null)
  const [hidden, setHidden] = useState<Set<string>>(HIDDEN_BY_DEFAULT)

  // Default to the region with the most resources (global only holds S3).
  const regions = stats.data?.byRegion ?? []
  const selectedRegion =
    region ?? regions.find((r) => r.key !== 'global')?.key ?? regions[0]?.key ?? null

  const allTypes = stats.data?.byType.map((c) => c.key) ?? []
  const types = allTypes.filter((t) => !hidden.has(t))

  const graph = useQuery({
    queryKey: ['graph', selectedRegion, types],
    queryFn: () => fetchGraph({ regions: [selectedRegion!], types }),
    enabled: selectedRegion !== null && types.length > 0,
  })

  const tooBig = (graph.data?.nodes.length ?? 0) > MAX_NODES

  return (
    <Stack h="100%" gap={0}>
      <Paper p="sm" radius={0} style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
        <Group align="center" gap="md">
          <Select
            placeholder="Region"
            data={regions.map((c) => ({ value: c.key, label: `${c.key} (${c.count})` }))}
            value={selectedRegion}
            onChange={setRegion}
            allowDeselect={false}
            searchable
            w={220}
          />
          <Chip.Group
            multiple
            value={types}
            onChange={(v) => setHidden(new Set(allTypes.filter((t) => !v.includes(t))))}
          >
            <Group gap={6}>
              {allTypes.map((t) => (
                <Chip key={t} value={t} size="xs" color={metaFor(t).color}>
                  {metaFor(t).label}
                </Chip>
              ))}
            </Group>
          </Chip.Group>
          {graph.data && (
            <Badge variant="default">
              {graph.data.nodes.length} nodes · {graph.data.edges.length} edges
            </Badge>
          )}
        </Group>
      </Paper>

      <Box style={{ flex: 1, minHeight: 0, position: 'relative' }}>
        {stats.data && regions.length === 0 && (
          <Text c="dimmed" ta="center" p="xl">
            No resources yet. Use Scan now in the header.
          </Text>
        )}
        {graph.isFetching && !graph.data && (
          <Group justify="center" p="xl">
            <Loader />
          </Group>
        )}
        {graph.error && (
          <Alert color="red" m="md">
            {graph.error.message}
          </Alert>
        )}
        {tooBig && (
          <Alert color="yellow" m="md">
            This view has {graph.data!.nodes.length} resources. Hide some types to draw the graph (limit {MAX_NODES}).
          </Alert>
        )}
        {graph.data && !tooBig && (
          <ReactFlowProvider>
            <GraphCanvas graph={graph.data} />
          </ReactFlowProvider>
        )}
      </Box>
    </Stack>
  )
}
