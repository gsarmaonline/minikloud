import type { Edge, Node } from '@xyflow/react'

import type { InventoryResource, RDSAccess } from './api'
import type { RegionColumn } from './board'

export const NODE_W = 210
export const NODE_H = 64
const HEADER_H = 42
const COLS = 4
const GAP_X = 16
const GAP_Y = 14
const REGION_GAP = 32
const INDENT = 28
const BAND = COLS * NODE_W + (COLS - 1) * GAP_X

export type BoardKind = 'region' | 'cluster' | 'namespace' | 'deployment' | 'rds' | 'instance' | 'ec2group'

export type BoardNodeData = {
  kind: BoardKind
  title: string
  detail: string
  state?: string
  type?: string
  arn?: string
  expandable: boolean
  expanded: boolean
  toggleId: string
  onToggle: (id: string) => void
}

export type BoardNode = Node<BoardNodeData, 'board'>

export function regionKey(region: string) {
  return `region:${region}`
}
export function clusterKey(arn: string) {
  return `cluster:${arn}`
}
export function namespaceKey(arn: string) {
  return `ns:${arn}`
}
export function ec2Key(region: string) {
  return `ec2:${region}`
}
export function rdsKey(arn: string) {
  return `rds:${arn}`
}

// siblingKeys are the expandable children of one parent. Opening one closes the
// others, so each parent shows a single open child.
export function siblingKeys(columns: RegionColumn[], id: string): string[] {
  if (id.startsWith('region:')) return columns.map((col) => regionKey(col.region))
  for (const col of columns) {
    const underRegion = [
      ...col.clusters.map((group) => clusterKey(group.cluster.arn)),
      ...col.databases.map((db) => rdsKey(db.arn)),
    ]
    if (col.instances.length > 2) underRegion.push(ec2Key(col.region))
    if (underRegion.includes(id)) return underRegion
    for (const group of col.clusters) {
      const namespaces = group.namespaces.map((ns) => namespaceKey(ns.namespace.arn))
      if (namespaces.includes(id)) return namespaces
    }
  }
  return [id]
}

// graphDefaultExpanded opens the busiest region (most clusters, then most
// databases) and leaves every other region as a collapsed header.
export function graphDefaultExpanded(columns: RegionColumn[]): Set<string> {
  const open = new Set<string>()
  const first = columns[0]
  if (first) open.add(regionKey(first.region))
  return open
}

interface Item {
  id: string
  data: BoardNodeData
  w?: number
  h?: number
}

// buildFlow lays regions out in bands that wrap within a fixed width, so the
// canvas grows downward. Edges run from a cluster or a standalone instance to
// each database its security group allows it to reach.
export function buildFlow(
  columns: RegionColumn[],
  access: RDSAccess[],
  expanded: ReadonlySet<string>,
  onToggle: (id: string) => void,
): { nodes: BoardNode[]; edges: Edge[] } {
  const accessByDb = new Map(access.map((db) => [db.arn, db]))
  const reaches = new Set<string>()
  for (const db of access) {
    for (const accessor of db.accessors) {
      if (accessor.type === 'ec2:instance') reaches.add(accessor.arn)
    }
  }

  const nodes: BoardNode[] = []
  const edges: Edge[] = []
  const visible = new Set<string>()
  let y = 0

  // depth indents a row under its parent and wraps it inside the region band.
  const place = (items: Item[], top: number, depth: number): number => {
    if (items.length === 0) return top
    const x0 = depth * INDENT
    const avail = Math.max(NODE_W, BAND - x0)
    const cols = Math.max(1, Math.floor((avail + GAP_X) / (NODE_W + GAP_X)))
    const rows = Math.ceil(items.length / cols)
    const rowH = items[0].h ?? NODE_H
    items.forEach((item, i) => {
      const col = i % cols
      const row = Math.floor(i / cols)
      const w = item.w ?? NODE_W
      const h = item.h ?? NODE_H
      visible.add(item.id)
      nodes.push({
        id: item.id,
        type: 'board',
        position: { x: x0 + col * (NODE_W + GAP_X), y: top + row * (rowH + GAP_Y) },
        data: item.data,
        width: w,
        height: h,
        style: { width: w, height: h },
        draggable: false,
        connectable: false,
      })
    })
    return top + rows * rowH + (rows - 1) * GAP_Y + GAP_Y
  }

  for (const col of columns) {
    const id = regionKey(col.region)
    const open = expanded.has(id)
    const summary = [
      col.clusters.length ? `${col.clusters.length} clusters` : '',
      col.databases.length ? `${col.databases.length} databases` : '',
      col.instances.length ? `${col.instances.length} other EC2` : '',
    ]
      .filter(Boolean)
      .join(' · ')
    y = place(
      [
        {
          id,
          w: open ? BAND : 420,
          h: HEADER_H,
          data: base(onToggle, {
            kind: 'region',
            title: col.region,
            detail: summary || 'empty',
            expandable: true,
            expanded: open,
            toggleId: id,
          }),
        },
      ],
      y,
      0,
    )
    if (!open) {
      y += REGION_GAP - GAP_Y
      continue
    }

    const clusterItems: Item[] = col.clusters.map(({ cluster, groups, namespaces }) => {
      const count = groups.reduce((n, g) => n + g.instances.length, 0)
      const key = clusterKey(cluster.arn)
      return {
        id: cluster.arn,
        data: base(onToggle, {
          kind: 'cluster',
          title: cluster.name,
          detail: clusterDetail(count, namespaces.length),
          state: cluster.state,
          type: cluster.type,
          arn: cluster.arn,
          expandable: count > 0 || namespaces.length > 0,
          expanded: expanded.has(key),
          toggleId: key,
        }),
      }
    })
    y = place(clusterItems, y, 1)

    for (const { cluster, groups, namespaces } of col.clusters) {
      const sources = [cluster.arn, ...groups.flatMap((g) => g.instances.map((i) => i.arn))]
      for (const other of columns) {
        for (const db of other.databases) pushAccess(edges, accessByDb, sources, cluster.arn, db.arn)
      }
      if (!expanded.has(clusterKey(cluster.arn))) continue
      const nsItems: Item[] = namespaces.map(({ namespace, deployments }) => {
        const key = namespaceKey(namespace.arn)
        return {
          id: namespace.arn,
          data: base(onToggle, {
            kind: 'namespace',
            title: namespace.name,
            detail: deployments.length === 1 ? '1 deployment' : `${deployments.length} deployments`,
            state: namespace.state,
            type: namespace.type,
            arn: namespace.arn,
            expandable: deployments.length > 0,
            expanded: expanded.has(key),
            toggleId: key,
          }),
        }
      })
      y = place(nsItems, y, 2)
      for (const { namespace, deployments } of namespaces) {
        if (!expanded.has(namespaceKey(namespace.arn))) continue
        y = place(
          deployments.map((dep) => ({
            id: dep.arn,
            data: base(onToggle, {
              kind: 'deployment',
              title: dep.name,
              detail: dep.state ? `${namespace.name} · ${dep.state}` : namespace.name,
              type: dep.type,
              arn: dep.arn,
              expandable: false,
              expanded: false,
              toggleId: '',
            }),
          })),
          y,
          3,
        )
      }
      const members: Item[] = groups.flatMap((group) =>
        group.instances.map((inst) => ({
          id: inst.arn,
          data: base(onToggle, {
            kind: 'instance',
            title: inst.name,
            detail: group.title ? `${cluster.name} · ${group.title}` : cluster.name,
            state: inst.state,
            type: inst.type,
            arn: inst.arn,
            expandable: false,
            expanded: false,
            toggleId: '',
          }),
        })),
      )
      y = place(members, y, 2)
    }

    const dbItems: Item[] = col.databases.map((db) => {
      const entry = accessByDb.get(db.arn)
      const n = entry?.accessors.length ?? 0
      return {
        id: db.arn,
        data: base(onToggle, {
          kind: 'rds',
          title: db.name,
          detail: [entry?.engine, entry?.port ? String(entry.port) : '', n ? `${n} can reach` : '']
            .filter(Boolean)
            .join(' · '),
          state: db.state,
          type: db.type,
          arn: db.arn,
          expandable: false,
          expanded: false,
          toggleId: '',
        }),
      }
    })
    y = place(dbItems, y, 1)

    const linked = col.instances.filter((inst) => reaches.has(inst.arn))
    const rest = col.instances.filter((inst) => !reaches.has(inst.arn))
    const ec2Items: Item[] = linked.map((inst) => instanceItem(inst, onToggle))
    const showRest = rest.length > 0 && (rest.length <= 2 || expanded.has(ec2Key(col.region)))
    if (showRest) ec2Items.push(...rest.map((inst) => instanceItem(inst, onToggle)))
    else if (rest.length > 2) {
      const key = ec2Key(col.region)
      ec2Items.push({
        id: key,
        data: base(onToggle, {
          kind: 'ec2group',
          title: 'Other EC2',
          detail: `${rest.length} instances, none reach a database`,
          type: 'ec2:instance',
          expandable: true,
          expanded: false,
          toggleId: key,
        }),
      })
    }
    y = place(ec2Items, y, 1)

    for (const inst of linked) {
      for (const other of columns) {
        for (const db of other.databases) pushAccess(edges, accessByDb, [inst.arn], inst.arn, db.arn)
      }
    }

    y += REGION_GAP - GAP_Y
  }

  return {
    nodes,
    edges: edges.filter((edge) => visible.has(edge.source) && visible.has(edge.target)),
  }
}

function clusterDetail(nodes: number, namespaces: number): string {
  const parts: string[] = []
  if (nodes) parts.push(nodes === 1 ? '1 node' : `${nodes} nodes`)
  if (namespaces) parts.push(namespaces === 1 ? '1 namespace' : `${namespaces} namespaces`)
  return parts.length ? parts.join(' · ') : '0 nodes'
}

function instanceItem(inst: InventoryResource, onToggle: (id: string) => void): Item {
  return {
    id: inst.arn,
    data: base(onToggle, {
      kind: 'instance',
      title: inst.name,
      detail: 'outside EKS',
      state: inst.state,
      type: inst.type,
      arn: inst.arn,
      expandable: false,
      expanded: false,
      toggleId: '',
    }),
  }
}

function base(onToggle: (id: string) => void, data: Omit<BoardNodeData, 'onToggle'>): BoardNodeData {
  return { ...data, onToggle }
}

function pushAccess(
  edges: Edge[],
  accessByDb: Map<string, RDSAccess>,
  sources: string[],
  sourceId: string,
  dbArn: string,
) {
  const entry = accessByDb.get(dbArn)
  if (!entry) return
  const vias = new Set<string>()
  for (const accessor of entry.accessors) {
    if (!sources.includes(accessor.arn)) continue
    for (const via of accessor.via) vias.add(via)
  }
  if (vias.size === 0) return
  const id = `access:${sourceId}->${dbArn}`
  if (edges.some((edge) => edge.id === id)) return
  const list = [...vias]
  const first = list[0].length > 28 ? `${list[0].slice(0, 26)}…` : list[0]
  edges.push({
    id,
    source: sourceId,
    target: dbArn,
    label: list.length === 1 ? first : `${first} +${list.length - 1}`,
    type: 'smoothstep',
    style: { stroke: 'var(--mantine-color-blue-5)', strokeWidth: 1.25 },
    labelStyle: { fontSize: 10, fill: 'var(--mantine-color-dimmed)' },
  })
}
