import type { InventoryGraph, InventoryResource } from './api'

export interface InstanceGroup {
  key: string
  title: string | null
  instances: InventoryResource[]
}

export interface NamespaceGroup {
  namespace: InventoryResource
  deployments: InventoryResource[]
}

export interface ClusterGroup {
  cluster: InventoryResource
  groups: InstanceGroup[]
  namespaces: NamespaceGroup[]
}

export interface RegionColumn {
  region: string
  clusters: ClusterGroup[]
  databases: InventoryResource[]
  instances: InventoryResource[]
}

const CLUSTER_TAG = 'kubernetes.io/cluster/'

// clusterName is the EKS cluster a worker belongs to. Managed node groups set
// eks:cluster-name; other workers set aws:eks:cluster-name.
export function clusterName(tags: Record<string, string> | null | undefined): string {
  if (!tags) return ''
  const named = tags['eks:cluster-name'] || tags['aws:eks:cluster-name']
  if (named) return named
  for (const [key, value] of Object.entries(tags)) {
    if (key.startsWith(CLUSTER_TAG) && value === 'owned') return key.slice(CLUSTER_TAG.length)
  }
  return ''
}

function byName(a: InventoryResource, b: InventoryResource): number {
  return a.name.localeCompare(b.name) || a.arn.localeCompare(b.arn)
}

// regionColumns groups a graph into regions, with EKS clusters (and the
// instances that belong to them), RDS instances, and EC2 that is outside EKS.
export function regionColumns(graph: InventoryGraph): RegionColumn[] {
  const clusters = graph.nodes.filter((n) => n.type === 'eks:cluster').sort(byName)
  const nodegroups = graph.nodes.filter((n) => n.type === 'eks:nodegroup')
  const instances = graph.nodes.filter((n) => n.type === 'ec2:instance')
  const databases = graph.nodes.filter((n) => n.type === 'rds:db-instance')
  const byArn = new Map(graph.nodes.map((n) => [n.arn, n]))
  const clusterByKey = new Map(clusters.map((c) => [`${c.region}/${c.name}`, c]))

  const ngCluster = new Map<string, string>()
  for (const edge of graph.edges) {
    if (edge.kind !== 'member-of') continue
    const source = byArn.get(edge.source)
    const target = byArn.get(edge.target)
    if (source?.type === 'eks:nodegroup' && target?.type === 'eks:cluster') {
      ngCluster.set(source.arn, target.arn)
    }
  }

  const membership = new Map<string, { clusterArn: string; nodegroupArn: string | null }>()
  for (const inst of instances) {
    let nodegroupArn: string | null = null
    let clusterArn: string | null = null
    for (const edge of graph.edges) {
      if (edge.kind !== 'member-of' || edge.source !== inst.arn) continue
      const target = byArn.get(edge.target)
      if (target?.type === 'eks:nodegroup') nodegroupArn = target.arn
      if (target?.type === 'eks:cluster') clusterArn = target.arn
    }
    if (nodegroupArn) {
      const viaGroup = ngCluster.get(nodegroupArn)
      if (viaGroup) clusterArn = viaGroup
    }
    if (!clusterArn) {
      const name = clusterName(inst.tags)
      clusterArn = (name && clusterByKey.get(`${inst.region}/${name}`)?.arn) || null
    }
    if (clusterArn) membership.set(inst.arn, { clusterArn, nodegroupArn })
  }

  const columns = new Map<string, RegionColumn>()
  const column = (region: string): RegionColumn => {
    let found = columns.get(region)
    if (!found) {
      found = { region, clusters: [], databases: [], instances: [] }
      columns.set(region, found)
    }
    return found
  }

  for (const cluster of clusters) {
    const members = instances.filter((inst) => membership.get(inst.arn)?.clusterArn === cluster.arn)
    const groups: InstanceGroup[] = []
    const placed = new Set<string>()
    const ngs = nodegroups
      .filter((ng) => ngCluster.get(ng.arn) === cluster.arn || ng.resourceId.startsWith(`${cluster.name}/`))
      .sort(byName)
    for (const ng of ngs) {
      const rows = members
        .filter(
          (inst) =>
            membership.get(inst.arn)?.nodegroupArn === ng.arn || inst.tags?.['eks:nodegroup-name'] === ng.name,
        )
        .sort(byName)
      for (const inst of rows) placed.add(inst.arn)
      groups.push({ key: ng.arn, title: ng.name, instances: rows })
    }
    const direct = members.filter((inst) => !placed.has(inst.arn)).sort(byName)
    if (direct.length > 0) groups.push({ key: `${cluster.arn}-nodes`, title: null, instances: direct })
    column(cluster.region).clusters.push({ cluster, groups, namespaces: [] })
  }

  const nsByCluster = new Map<string, NamespaceGroup[]>()
  const nsByArn = new Map<string, NamespaceGroup>()
  for (const ns of graph.nodes.filter((n) => n.type === 'k8s:namespace').sort(byName)) {
    let clusterArn = ''
    for (const edge of graph.edges) {
      if (edge.kind === 'member-of' && edge.source === ns.arn && byArn.get(edge.target)?.type === 'eks:cluster') {
        clusterArn = edge.target
      }
    }
    if (!clusterArn) continue
    const group: NamespaceGroup = { namespace: ns, deployments: [] }
    nsByArn.set(ns.arn, group)
    const list = nsByCluster.get(clusterArn) ?? []
    list.push(group)
    nsByCluster.set(clusterArn, list)
  }
  for (const dep of graph.nodes.filter((n) => n.type === 'k8s:deployment').sort(byName)) {
    for (const edge of graph.edges) {
      if (edge.kind !== 'member-of' || edge.source !== dep.arn) continue
      nsByArn.get(edge.target)?.deployments.push(dep)
    }
  }
  for (const col of columns.values()) {
    for (const group of col.clusters) group.namespaces = nsByCluster.get(group.cluster.arn) ?? []
  }

  for (const db of databases) column(db.region).databases.push(db)
  for (const inst of instances) {
    if (!membership.has(inst.arn)) column(inst.region).instances.push(inst)
  }

  for (const col of columns.values()) {
    col.databases.sort(byName)
    col.instances.sort(byName)
  }

  return [...columns.values()].sort((a, b) => {
    if (b.clusters.length !== a.clusters.length) return b.clusters.length - a.clusters.length
    if (b.databases.length !== a.databases.length) return b.databases.length - a.databases.length
    return a.region.localeCompare(b.region)
  })
}
