export type Health = { status: string }
export type User = { id: number; username: string }

export type NodeStatus = 'pending' | 'online' | 'offline'

export type NodeFacts = {
  hostname?: string
  os?: string
  kernel?: string
  arch?: string
  cpus?: number
  memory_mb?: number
  uptime_s?: number
}

export type Node = {
  id: number
  name: string
  host: string
  port: number
  username: string
  auth_method: AuthMethod
  status: NodeStatus
  last_error?: string
  last_checked_at: string | null
  host_key_fingerprint?: string
  facts: NodeFacts
  created_at: string
  cluster_id: number | null
  k3s: { role: '' | 'server' | 'agent'; status: K3sStatus; version?: string }
  last_job_id: number | null
}

export type K3sStatus = 'none' | 'installing' | 'installed' | 'failed' | 'uninstalling'

export type Cluster = {
  id: number
  name: string
  server_node_id: number | null
  has_kubeconfig: boolean
  created_at: string
  node_count: number
  servers: number
  agents: number
}

export type K8sNode = {
  name: string
  ready: boolean
  roles: string[]
  kubelet_version: string
  internal_ip: string
}

export type ClusterDetail = Cluster & {
  nodes: Node[]
  k8s_nodes: K8sNode[] | null
  k8s_error?: string
}

export type Job = {
  id: number
  node_id: number | null
  kind: string
  status: 'running' | 'succeeded' | 'failed'
  log: string
  error?: string
  started_at: string
  finished_at: string | null
}

export type PlatformAction = 'none' | 'install' | 'upgrade' | 'update' | 'remove' | 'absent'

export type PlatformComponent = {
  name: string
  title: string
  description: string
  optional: boolean
  enabled: boolean
  namespace: string
  version: string
  /** Recorded version; empty when not installed. */
  installed: string
  action: PlatformAction
}

export type Platform = {
  bundle: string
  /** Bundle the cluster last applied completely; empty before the first. */
  applied: string
  changes: number
  components: PlatformComponent[]
  unknown: string[]
  ready: boolean
  last_job: Job | null
}

export type AuthMethod = 'minikloud_key' | 'password' | 'private_key'

/** How minikloud logs in to a node. Secrets are write-only. */
export type NodeAuth = {
  username: string
  auth_method: AuthMethod
  /** Stored (encrypted) when auth_method is "password". */
  password?: string
  /** Stored (encrypted) when auth_method is "private_key". */
  private_key?: string
  passphrase?: string
  /** With "minikloud_key": log in once to install the key. Never stored. */
  install_password?: string
}

export type NewNode = NodeAuth & {
  name: string
  host: string
  port: number
}

export type SSHKey = { public_key: string; fingerprint: string }

export class ApiError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`
    try {
      const data = (await res.json()) as { error?: string }
      if (data.error) message = data.error
    } catch {
      // non-JSON error body; keep the status text
    }
    throw new ApiError(res.status, message)
  }
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

export const api = {
  health: () => request<Health>('GET', '/api/health'),

  /** Returns the logged-in user, or null when there is no valid session. */
  me: async (): Promise<User | null> => {
    try {
      return await request<User>('GET', '/api/auth/me')
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null
      throw err
    }
  },
  login: (username: string, password: string) =>
    request<User>('POST', '/api/auth/login', { username, password }),
  logout: () => request<void>('POST', '/api/auth/logout', {}),

  sshKey: () => request<SSHKey>('GET', '/api/ssh-key'),
  nodes: () => request<Node[]>('GET', '/api/nodes'),
  createNode: (n: NewNode) => request<Node>('POST', '/api/nodes', n),
  deleteNode: (id: number) => request<void>('DELETE', `/api/nodes/${id}`),
  checkNode: (id: number) => request<Node>('POST', `/api/nodes/${id}/check`, {}),
  resetNodeHostKey: (id: number) => request<Node>('POST', `/api/nodes/${id}/reset-host-key`, {}),
  setNodeAuth: (id: number, auth: NodeAuth) => request<Node>('PUT', `/api/nodes/${id}/auth`, auth),
  setNodeCluster: (id: number, clusterId: number | null) =>
    request<Node>('PUT', `/api/nodes/${id}/cluster`, { cluster_id: clusterId }),
  installK3s: (id: number) => request<Job>('POST', `/api/nodes/${id}/k3s/install`, {}),
  uninstallK3s: (id: number) => request<Job>('POST', `/api/nodes/${id}/k3s/uninstall`, {}),

  clusters: () => request<Cluster[]>('GET', '/api/clusters'),
  cluster: (id: number) => request<ClusterDetail>('GET', `/api/clusters/${id}`),
  createCluster: (name: string) => request<Cluster>('POST', '/api/clusters', { name }),
  deleteCluster: (id: number) => request<void>('DELETE', `/api/clusters/${id}`),
  kubeconfigUrl: (id: number) => `/api/clusters/${id}/kubeconfig`,

  job: (id: number) => request<Job>('GET', `/api/jobs/${id}`),
  platform: (clusterId: number) => request<Platform>('GET', `/api/clusters/${clusterId}/platform`),
  setPlatformAddons: (clusterId: number, addons: string[]) =>
    request<Platform>('PUT', `/api/clusters/${clusterId}/platform/addons`, { addons }),
  applyPlatform: (clusterId: number) =>
    request<Job>('POST', `/api/clusters/${clusterId}/platform/apply`, {}),
}
