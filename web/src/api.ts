export type ResourceKind = 'vpc' | 'subnet' | 'eks_cluster' | 'eks_nodegroup' | 'rds_instance'

export interface ResourceType {
  kind: ResourceKind
  label: string
  category: 'network' | 'compute' | 'database'
  description: string
}

// ---- inventory ----

export interface InventoryResource {
  arn: string
  accountId: string
  region: string
  service: string
  type: string
  resourceId: string
  name: string
  state: string
  tags: Record<string, string>
  collector: string
  firstSeen: string
  lastSeen: string
  deletedAt?: string
}

export interface Related {
  direction: 'out' | 'in'
  kind: string
  arn: string
  type?: string
  name?: string
  known: boolean
}

export interface ResourceDetail extends InventoryResource {
  data: unknown
  related: Related[]
}

export interface CollectorError {
  collector: string
  region: string
  error: string
}

export type ScanStatus = 'running' | 'succeeded' | 'partial' | 'failed'

export interface Scan {
  id: number
  trigger: 'scheduled' | 'manual'
  status: ScanStatus
  accountId: string
  startedAt: string
  finishedAt?: string
  resourceCount: number
  errors: CollectorError[]
  error?: string
}

export interface Count {
  key: string
  count: number
}

export interface Stats {
  total: number
  byType: Count[]
  byRegion: Count[]
}

export interface GraphEdge {
  source: string
  target: string
  kind: string
}

export interface InventoryGraph {
  nodes: InventoryResource[]
  edges: GraphEdge[]
}

export interface ResourceFilter {
  regions?: string[]
  types?: string[]
  q?: string
  deleted?: boolean
}

export class ApiError extends Error {
  readonly status: number

  constructor(message: string, status: number) {
    super(message)
    this.status = status
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, init)
  const body = await res.json().catch(() => null)
  if (!res.ok) {
    throw new ApiError(body?.error ?? `${res.status} ${res.statusText}`, res.status)
  }
  return body as T
}

function filterParams(f: ResourceFilter): URLSearchParams {
  const p = new URLSearchParams()
  if (f.regions?.length) p.set('region', f.regions.join(','))
  if (f.types?.length) p.set('type', f.types.join(','))
  if (f.q) p.set('q', f.q)
  if (f.deleted) p.set('deleted', 'true')
  return p
}

export const fetchResourceTypes = () => request<ResourceType[]>('/api/resource-types')

export const fetchScans = () => request<{ scans: Scan[]; runningId: number }>('/api/scans?limit=50')

export const triggerScan = () => request<Scan>('/api/scans', { method: 'POST' })

export const fetchStats = () => request<Stats>('/api/inventory/stats')

export function fetchResources(f: ResourceFilter, limit: number, offset: number) {
  const p = filterParams(f)
  p.set('limit', String(limit))
  p.set('offset', String(offset))
  return request<{ items: InventoryResource[]; total: number }>(`/api/resources?${p}`)
}

export const fetchResource = (arn: string) =>
  request<ResourceDetail>(`/api/resources/detail?arn=${encodeURIComponent(arn)}`)

export const fetchGraph = (f: ResourceFilter) =>
  request<InventoryGraph>(`/api/inventory/graph?${filterParams(f)}`)

export interface RDSAccessor {
  arn: string
  name: string
  type: string
  region: string
  via: string[]
}

export interface RDSAccess {
  arn: string
  name: string
  region: string
  engine?: string
  port: number
  accessors: RDSAccessor[]
}

export const fetchRDSAccess = () => request<{ databases: RDSAccess[] }>('/api/inventory/rds-access')
