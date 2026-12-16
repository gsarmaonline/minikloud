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
  disk_free_mb?: number
  disk_total_mb?: number
}

export type Node = {
  id: number
  name: string
  host: string
  /** The public address of a server that is reached on the tailnet at host. */
  public_host?: string
  port: number
  username: string
  auth_method: AuthMethod
  status: NodeStatus
  last_error?: string
  last_checked_at: string | null
  host_key_fingerprint?: string
  facts: NodeFacts
  /** Problems that do not stop the node working yet, such as a nearly full disk. */
  warnings: string[]
  created_at: string
  cluster_id: number | null
  k3s: { role: '' | 'server' | 'agent'; status: K3sStatus; version?: string }
  last_job_id: number | null
  /** A server minikloud created at a cloud provider: destroy it, do not just delete it. */
  cloud: boolean
}

/** What a cluster's cloud servers should be, and how they are. */
export type CloudStatus = {
  cluster_id: number
  account_id: number
  provider: string
  size: string
  location: string
  wanted: number
  actual: number
  status: 'pending' | 'in_sync' | 'drifted' | 'failed'
  message: string
  attempts: number
  working: boolean
  next_attempt?: string
  observed_at?: string
  /** How the servers are managed: through the provider's API, or with Terraform. */
  driver: 'native' | 'terraform'
  state?: string
  state_locked?: boolean
  can_adopt: boolean
  can_export: boolean
}

/** A Terraform state minikloud keeps. The token is only in the answer that makes or replaces it. */
export type TerraformState = {
  name: string
  address: string
  locked: boolean
  token?: string
  backend?: string
}

export type ResourceKind = 'postgres' | 'mysql' | 'redis' | 'bucket' | 'dns'

/** One place of the capability map: a kind at a provider. */
export type CapabilityCell = {
  kind: ResourceKind
  provider: string
  modules?: string[]
  tested?: 'real' | 'double' | 'none'
  in_cluster?: boolean
}

export type ResourceModule = {
  id: string
  provider: string
  kind: ResourceKind
  title: string
  variables: Record<string, { type: string; required?: boolean; default?: string }>
  outputs: Record<string, { secret?: boolean }>
  data_bearing: boolean
  tested: 'real' | 'double' | 'none'
  constraints?: Record<string, string>
}

export type Capabilities = {
  providers: string[]
  kinds: ResourceKind[]
  map: CapabilityCell[]
  modules: ResourceModule[]
}

/** What was measured: one series per measure, and per node for a cluster. */
export type Metrics = {
  from: number
  to: number
  step: number
  series: { metric: string; label?: string; points: { t: number; v: number }[] }[]
  /** Why nothing could be read, and whether that is because no cluster keeps measurements. */
  error?: string
  no_home?: boolean
}

/** The cluster whose VictoriaMetrics keeps the measurements. */
export type MetricsHome = { cluster_id: number | null; cluster_name?: string; error?: string }
export type MetricsRange = '1h' | '6h' | '24h' | '7d' | '14d'

export type PgTable = {
  schema: string
  name: string
  rows: number
  bytes: number
  indexes: number
  seq_scan: number
  idx_scan: number
  dead: number
}
export type PgStats = {
  version: string
  size: number
  connections: number
  max_connections: number
  commits: number
  rollbacks: number
  blks_hit: number
  blks_read: number
  deadlocks: number
  temp_bytes: number
  since?: string
}
export type PgIndex = {
  schema?: string
  table?: string
  name: string
  def: string
  unique: boolean
  primary: boolean
  valid: boolean
  bytes: number
  scans: number
  tup_read: number
  tup_fetch: number
  blks_hit: number
  blks_read: number
}
export type PgMeta = {
  columns: { name: string; type: string; nullable: boolean; default: string | null }[]
  indexes: {
    name: string
    def: string
    unique: boolean
    primary: boolean
    valid: boolean
    bytes: number
    scans: number
    tup_read: number
    tup_fetch: number
    blks_hit: number
    blks_read: number
  }[]
  constraints: { name: string; type: string; def: string }[]
  stats: Record<'kind' | 'last_vacuum' | 'last_analyze', string | null> &
    Record<
      | 'table_bytes' | 'index_bytes' | 'total_bytes' | 'seq_scan' | 'seq_tup_read' | 'idx_scan' | 'idx_tup_fetch'
      | 'inserts' | 'updates' | 'deletes' | 'live' | 'dead' | 'heap_blks_hit' | 'heap_blks_read' | 'idx_blks_hit' | 'idx_blks_read',
      number | null
    >
}
/** What a statement returned: rows, or the database's own words (such as "UPDATE 3"). */
export type QueryResult = {
  columns?: string[]
  rows?: (string | null)[][]
  truncated?: boolean
  text?: string
  ms: number
  error?: string
}

/** What a data service holds, in the shape of its engine. */
export type DataView = {
  engine: 'postgres' | 'redis' | 's3'
  error?: string
  tables?: PgTable[]
  pg_stats?: PgStats
  indexes?: PgIndex[]
  meta?: PgMeta
  table?: string
  columns?: string[]
  rows?: (string | null)[][]
  offset?: number
  limit?: number
  has_more?: boolean
  db_size?: number
  keys?: string[]
  cursor?: string
  key?: { key: string; type: string; ttl: number; size: number; value: unknown; cut?: boolean }
  bucket?: string
  prefix?: string
  objects?: { name: string; dir?: boolean; size: number; modified?: string; type?: string }[]
  object?: { key: string; name: string; size: number; modified?: string; type?: string; text?: string; binary?: boolean; cut?: boolean }
}

/** A database or cache that runs inside a cluster, declared by an app. */
export type Attachment = {
  app: string
  app_id: number
  environment?: string
  cluster_id: number
  cluster_name: string
  name: string
  engine: string
  version?: string
  status: AppStatus
}

/** A cloud resource an app asked for, or one that was kept when it stopped asking. */
export type AppResource = {
  app: string
  name: string
  kind: ResourceKind
  module: string
  account: string
  status: 'applied' | 'drifted' | 'failed' | 'detached'
  message?: string
  state: string
  state_locked?: boolean
  data_bearing: boolean
  tested: 'real' | 'double' | 'none'
  observed_at?: string
}

export type GitSyncMode = 'off' | 'export' | 'sync'
export type GitSyncItem = {
  kind: 'app' | 'cluster'
  cluster: string
  name?: string
  path?: string
  action: 'create' | 'update' | 'unchanged' | 'deploy' | 'delete' | 'orphan' | 'invalid'
  diff?: string
  error?: string
  note?: string
  applied?: boolean
  job_id?: number
}
export type GitSyncReport = {
  mode: GitSyncMode
  commit?: string
  changed?: boolean
  items: GitSyncItem[]
  skipped?: string[]
  error?: string
}
export type GitSync = {
  repo: string
  branch: string
  mode: GitSyncMode
  /** Sync deletes an app whose file was removed from the repository. */
  prune: boolean
  has_token: boolean
  /** Resource changes that wait for a person to approve them. */
  awaiting_approval: { app: string; resource: string; message: string }[]
  hook_path: string
  hook_secret: string
  last_commit?: string
  last_run?: string
  last_error?: string
  report?: GitSyncReport
}

export type SecretStore = {
  kind: 'builtin' | 'openbao' | 'openbao-cluster'
  cluster_id?: number
  address?: string
  mount?: string
  has_token: boolean
  /** Why the chosen store cannot be used right now. */
  error?: string
}
/** The OpenBao add-on of one cluster. */
export type OpenBaoCluster = {
  cluster_id: number
  cluster_name: string
  installed: boolean
  running: boolean
  initialized: boolean
  sealed: boolean
  ready: boolean
  error?: string
}
export type Secrets = { kind: string; secrets: string[]; error?: string }

export type ApiToken = {
  id: number
  name: string
  created_at: string
  last_used_at: string | null
  /** Only in the answer to creating it. */
  token?: string
}

export type ImportKind = 'bucket' | 'database' | 'cache' | 'server' | 'secret' | 'cluster'

/** A node of an imported cluster. */
export type ImportNode = {
  name: string
  ready: boolean
  version: string
  instance_type: string
  zone: string
  group: string
  ip: string
  cpu: string
  memory: string
}

/** What runs in an imported cluster under one name. */
export type ClusterApp = {
  namespace: string
  name: string
  workloads: { kind: string; name: string; ready: number; desired: number; images: string[] }[]
  pods: { name: string; phase: string; restarts: number; node: string; containers: string[] }[]
}

/** Something that exists in a cloud account and was imported to be shown. */
export type CloudImport = {
  id: number
  account_id: number
  account: string
  kind: ImportKind
  name: string
  region: string
  tags: Record<string, string>
  details: Record<string, string>
  nodes: ImportNode[]
  status: 'ok' | 'missing' | 'error'
  message?: string
  imported_at: string
  synced_at: string
}

export type ImportCandidate = {
  id: string
  name: string
  region: string
  tags: Record<string, string>
  details: Record<string, string> | null
  imported: boolean
}

export type CloudAccount = {
  id: number
  name: string
  provider: string
  /** minikloud creates, changes and deletes nothing at the provider with a read-only account. */
  read_only: boolean
  created_at: string
}
export type CloudOptions = {
  locations: { name: string; description: string }[]
  sizes: { name: string; description: string; cpus: number; memory_gb: number; disk_gb: number; arch: string; monthly_eur?: string }[]
}

export type K3sStatus = 'none' | 'installing' | 'installed' | 'failed' | 'uninstalling'

export type Cluster = {
  id: number
  name: string
  /** "k3s": built by minikloud from SSH nodes. "kubeconfig": an existing cluster. */
  kind: 'k3s' | 'kubeconfig'
  /** The cert-manager ClusterIssuer of a kubeconfig cluster; empty means HTTP. */
  issuer?: string
  /** What minikloud can do for this kind of cluster. */
  capabilities: { nodes: boolean; platform: boolean; builds: boolean }
  /** The servers are on the tailnet, and reached there. */
  tailscale?: boolean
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
  app_id: number | null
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
  /** Installed only while a cluster setting, such as the certificate email, is set. */
  conditional: boolean
  /** Has a web UI that minikloud opens, signed in. */
  portal: boolean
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
  /** Let's Encrypt contact; empty means apps are served over HTTP only. */
  acme_email: string
  acme_staging: boolean
  /** False for a cluster minikloud did not install: no bundle is applied there. */
  managed: boolean
  issuer?: string
}

export type Workload = {
  namespace: string
  name: string
  kind: 'Deployment' | 'StatefulSet' | 'DaemonSet' | 'CronJob'
  desired: number
  ready: number
  schedule?: string
  last_run?: string
}

export type ComponentHealth = {
  name: string
  namespace: string
  workloads: Workload[]
  ready: boolean
}

export type ComponentDetail = {
  name: string
  title: string
  description: string
  namespace: string
  version: string
  installed: string
  /** Where the component's own web UI is, signed in. Absent when it has none. */
  portal_url?: string
  workloads: Workload[]
  pods: Pod[]
  error?: string
}

export type PlatformHealth = { components: ComponentHealth[]; error?: string }

export type Finding = {
  service?: string
  field: string
  disposition: 'mapped' | 'changed' | 'needs_input' | 'unsupported'
  summary: string
  reason?: string
  blocker?: boolean
}

export type ComposeImport = {
  /** The converted app as YAML. */
  spec: string
  findings: Finding[]
  deployable: boolean
  problem?: string
}

export type ImportRequest = {
  name?: string
  files: { name: string; content: string }[]
  env?: Record<string, string>
  extra?: Record<string, string>
}

export type AppStatus = 'draft' | 'deploying' | 'deployed' | 'failed'

export type App = {
  id: number
  name: string
  cluster_id: number
  cluster_name: string
  status: AppStatus
  deployed_at: string | null
  created_at: string
  /** The environment the app runs in, and the name its deployments share. */
  environment?: string
  base?: string
  /** In a protected environment: changes need the app's name as a confirmation. */
  protected?: boolean
  /** Only on a single app: the spec without secret values. */
  spec?: string
  /** Addresses served by the app's domains. */
  urls?: string[]
  /** Why the app cannot be deployed yet. */
  problem?: string
  last_job_id?: number | null
  /** The file in the Git sync repository that declares the app: it is changed there. */
  managed_by?: string
  /** The commit of that repository the editor is based on. */
  git_commit?: string
  /** The processes as this app runs them, with what can be scaled. */
  services?: AppService[]
  /** Risks to the app's data, such as backups kept only on the cluster they protect. */
  warnings?: string[]
}

export type AppService = { name: string; replicas: number; size: 'small' | 'medium' | 'large'; scheduled?: boolean }

/** One service a promotion would change. */
export type ImageChange = { service: string; current: string; next: string }

/** ask is the query that confirms a change to an app in a protected environment. */
function ask(confirm?: string, join = '?') {
  return confirm ? `${join}confirm=${encodeURIComponent(confirm)}` : ''
}

export type Environment = {
  id: number
  name: string
  cluster_id: number | null
  protected: boolean
  apps: number
  created_at: string
}

export type BackupSetting = {
  attachment: string
  engine: string
  enabled: boolean
  schedule?: string
  keep?: number
}

export type BackupFile = {
  attachment: string
  name: string
  size: number
  taken_at: string
  /** On the cluster's volume. */
  local: boolean
  /** In the offsite bucket. */
  offsite: boolean
}

/** Where a cluster copies backups to; the secret key is never returned. */
export type OffsiteTarget = {
  enabled: boolean
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key_id: string
  /** Backups and their file names are encrypted before they are uploaded. */
  encrypt: boolean
}

export type OffsiteInput = Omit<OffsiteTarget, 'enabled'> & { secret_access_key: string; encryption_password: string }

export type BackupCheck = {
  attachment: string
  file: string
  /** Where the tested copy was: the cluster's volume or the offsite bucket. */
  source: 'local' | 'offsite'
  status: 'ok' | 'failed' | 'skipped'
  detail: string
  checked_at: string
}
export type Backups = {
  settings: BackupSetting[]
  backups: BackupFile[]
  error?: string
  offsite: boolean
  /** Why the backups cannot be relied on. */
  warnings: string[]
  /** The last restore test of each database. */
  checks: BackupCheck[]
}

export type AppWorkloads = { workloads: Workload[]; error?: string }

export type Pod = {
  name: string
  process: string
  phase: string
  reason?: string
  ready: boolean
  restarts: number
  started_at?: string
  node?: string
  containers: string[]
  milli_cpu?: number
  memory_bytes?: number
}

export type Release = {
  id: number
  version: number
  status: 'running' | 'succeeded' | 'failed' | ''
  trigger: 'manual' | 'webhook' | 'rollback' | 'promote'
  created_at: string
  job_id: number | null
  images: Record<string, string>
}

export type Hook = { path: string; builds: boolean; secret?: string; require_signed: boolean }

export type AppPods = { pods: Pod[]; error?: string }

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
  metricsHome: () => request<MetricsHome>('GET', '/api/metrics/home'),
  setMetricsHome: (clusterId: number | null) => request<MetricsHome>('PUT', '/api/metrics/home', { cluster_id: clusterId }),
  metrics: (subject: string, range: MetricsRange) =>
    request<Metrics>('GET', `/api/metrics?subject=${encodeURIComponent(subject)}&range=${range}`),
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
  gitSync: () => request<GitSync>('GET', '/api/git-sync'),
  setGitSync: (input: { repo: string; branch: string; mode: GitSyncMode; prune: boolean; token?: string }) =>
    request<GitSync>('PUT', '/api/git-sync', input),
  gitSyncExport: () => request<GitSyncReport>('POST', '/api/git-sync/export', {}),
  gitSyncPlan: () => request<GitSyncReport>('POST', '/api/git-sync/plan', {}),
  gitSyncApply: () => request<GitSyncReport>('POST', '/api/git-sync/apply', {}),
  rotateGitSyncHook: () => request<GitSync>('POST', '/api/git-sync/rotate-hook', {}),
  secretStore: () => request<SecretStore>('GET', '/api/secret-store'),
  openbao: () => request<OpenBaoCluster[]>('GET', '/api/openbao'),
  setSecretStore: (input: { kind: string; address?: string; mount?: string; token?: string; cluster_id?: number }) =>
    request<SecretStore>('PUT', '/api/secret-store', input),
  secrets: () => request<Secrets>('GET', '/api/secrets'),
  putSecret: (name: string, value: string) => request<void>('PUT', `/api/secrets/${name}`, { value }),
  deleteSecret: (name: string) => request<void>('DELETE', `/api/secrets/${name}`),
  cloudAccounts: () => request<CloudAccount[]>('GET', '/api/cloud/accounts'),
  imports: (kind: ImportKind) => request<CloudImport[]>('GET', `/api/imports?kind=${kind}`),
  discoverImports: (accountId: number, kind: ImportKind) =>
    request<{ items: ImportCandidate[]; warning: string }>('GET', `/api/cloud/accounts/${accountId}/discover?kind=${kind}`),
  createImports: (accountId: number, kind: ImportKind, ids: string[]) =>
    request<{ imported: number }>('POST', '/api/imports', { account_id: accountId, kind, ids }),
  refreshImports: (kind: ImportKind) => request<CloudImport[]>('POST', `/api/imports/refresh?kind=${kind}`, {}),
  forgetImport: (id: number) => request<void>('DELETE', `/api/imports/${id}`),
  importedClusterApps: (id: number) => request<ClusterApp[]>('GET', `/api/imports/${id}/apps`),
  importedClusterLogs: (id: number, namespace: string, pod: string, container: string) =>
    request<{ logs: string }>('GET', `/api/imports/${id}/logs?${new URLSearchParams({ namespace, pod, container })}`),
  createCloudAccount: (input: { name: string; provider: string; token: string; read_only: boolean }) =>
    request<CloudAccount>('POST', '/api/cloud/accounts', input),
  /** confirm is the account's name, which the server asks for to turn read-only off. */
  setCloudAccountReadOnly: (id: number, readOnly: boolean, confirm?: string) =>
    request<CloudAccount>('PATCH', `/api/cloud/accounts/${id}${ask(confirm)}`, { read_only: readOnly }),
  deleteCloudAccount: (id: number) => request<void>('DELETE', `/api/cloud/accounts/${id}`),
  cloudOptions: (id: number) => request<CloudOptions>('GET', `/api/cloud/accounts/${id}/options`),
  apiTokens: () => request<ApiToken[]>('GET', '/api/tokens'),
  createApiToken: (name: string) => request<ApiToken>('POST', '/api/tokens', { name }),
  deleteApiToken: (id: number) => request<void>('DELETE', `/api/tokens/${id}`),
  tailscale: () => request<{ configured: boolean }>('GET', '/api/tailscale'),
  setTailscaleKey: (authKey: string) => request<{ configured: boolean }>('PUT', '/api/tailscale', { auth_key: authKey }),
  deleteTailscaleKey: () => request<void>('DELETE', '/api/tailscale'),
  provision: (clusterId: number, input: { account_id: number; count: number; size: string; location: string; tailscale?: boolean }) =>
    request<Job>('POST', `/api/clusters/${clusterId}/provision`, input),
  /** The cloud status of a cluster, or null when minikloud made no servers for it. */
  cloudStatus: async (clusterId: number): Promise<CloudStatus | null> => {
    try {
      return await request<CloudStatus>('GET', `/api/clusters/${clusterId}/cloud`)
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return null
      throw e
    }
  },
  reconcileCloud: (clusterId: number) => request<Job>('POST', `/api/clusters/${clusterId}/cloud/reconcile`, {}),
  adoptCluster: (clusterId: number) => request<Job>('POST', `/api/clusters/${clusterId}/terraform/adopt`, {}),
  terraformExportUrl: (clusterId: number) => `/api/clusters/${clusterId}/terraform`,
  replaceServer: (nodeId: number) => request<Job>('POST', `/api/nodes/${nodeId}/replace`, {}),
  newStateToken: (name: string) => request<TerraformState>('POST', `/api/tfstates/${name}/token`, {}),
  unlockState: (name: string) => request<void>('DELETE', `/api/tfstates/${name}/lock`),
  capabilities: () => request<Capabilities>('GET', '/api/cloud/capabilities'),
  destroyServer: (nodeId: number) => request<void>('POST', `/api/nodes/${nodeId}/destroy`, {}),
  createCluster: (input: { name: string; kind?: Cluster['kind']; kubeconfig?: string }) =>
    request<Cluster>('POST', '/api/clusters', input),
  deleteCluster: (id: number) => request<void>('DELETE', `/api/clusters/${id}`),
  kubeconfigUrl: (id: number) => `/api/clusters/${id}/kubeconfig`,

  job: (id: number) => request<Job>('GET', `/api/jobs/${id}`),
  platform: (clusterId: number) => request<Platform>('GET', `/api/clusters/${clusterId}/platform`),
  setPlatformAddons: (clusterId: number, addons: string[]) =>
    request<Platform>('PUT', `/api/clusters/${clusterId}/platform/addons`, { addons }),
  applyPlatform: (clusterId: number) =>
    request<Job>('POST', `/api/clusters/${clusterId}/platform/apply`, {}),
  offsite: (clusterId: number) => request<OffsiteTarget>('GET', `/api/clusters/${clusterId}/offsite`),
  alerts: (clusterId: number) => request<{ enabled: boolean; host?: string }>('GET', `/api/clusters/${clusterId}/alerts`),
  setAlerts: (clusterId: number, url: string) =>
    request<{ enabled: boolean; host?: string }>('PUT', `/api/clusters/${clusterId}/alerts`, { url }),
  testAlerts: (clusterId: number) =>
    request<{ ok: boolean; error?: string }>('POST', `/api/clusters/${clusterId}/alerts/test`, {}),
  testOffsite: (clusterId: number, input: Partial<OffsiteInput>) =>
    request<{ ok: boolean; output: string }>('POST', `/api/clusters/${clusterId}/offsite/test`, input),
  setOffsite: (clusterId: number, input: Partial<OffsiteInput>) =>
    request<OffsiteTarget>('PUT', `/api/clusters/${clusterId}/offsite`, input),
  setTLS: (clusterId: number, email: string, staging: boolean) =>
    request<Platform>('PUT', `/api/clusters/${clusterId}/tls`, { email, staging }),
  setIssuer: (clusterId: number, issuer: string) =>
    request<Platform>('PUT', `/api/clusters/${clusterId}/tls`, { issuer }),
  component: (clusterId: number, name: string) =>
    request<ComponentDetail>('GET', `/api/clusters/${clusterId}/platform/components/${name}`),
  componentLogs: (clusterId: number, name: string, pod: string, container: string, tail: number, previous: boolean) =>
    request<{ log: string }>(
      'GET',
      `/api/clusters/${clusterId}/platform/components/${name}/logs?${new URLSearchParams({ pod, container, tail: String(tail), previous: String(previous) })}`,
    ),
  platformHealth: (clusterId: number) =>
    request<PlatformHealth>('GET', `/api/clusters/${clusterId}/platform/health`),

  importCompose: (req: ImportRequest) => request<ComposeImport>('POST', '/api/compose/import', req),
  apps: () => request<App[]>('GET', '/api/apps'),
  app: (id: number) => request<App>('GET', `/api/apps/${id}`),
  createApp: (clusterId: number, spec: string, environment?: string) =>
    request<App>('POST', '/api/apps', { cluster_id: clusterId, spec, environment }),
  updateAppSpec: (id: number, spec: string, all = false, base?: string) =>
    request<App>('PUT', `/api/apps/${id}/spec`, { spec, all, base }),
  scaleApp: (id: number, services: Record<string, { replicas: number; size: string }>, deploy: boolean, base?: string, confirm?: string) =>
    request<{ app: App; job?: Job }>('PUT', `/api/apps/${id}/scale${ask(confirm)}`, { services, deploy, base }),
  environments: () => request<Environment[]>('GET', '/api/environments'),
  createEnvironment: (name: string, clusterId: number | null, isProtected: boolean) =>
    request<Environment>('POST', '/api/environments', { name, cluster_id: clusterId, protected: isProtected }),
  setEnvironmentProtected: (id: number, isProtected: boolean) =>
    request<Environment>('PATCH', `/api/environments/${id}`, { protected: isProtected }),
  promotionPlan: (id: number, from: number) => request<ImageChange[]>('GET', `/api/apps/${id}/promote?from=${from}`),
  promote: (id: number, from: number, confirm?: string) =>
    request<Job>('POST', `/api/apps/${id}/promote?from=${from}${ask(confirm, '&')}`, {}),
  deleteEnvironment: (id: number) => request<void>('DELETE', `/api/environments/${id}`),
  addToEnvironment: (id: number, environment: string, clusterId?: number) =>
    request<App>('POST', `/api/apps/${id}/environments`, { environment, cluster_id: clusterId ?? 0 }),
  deployApp: (id: number, confirm?: string, allowResourceChanges?: boolean) =>
    request<Job>('POST', `/api/apps/${id}/deploy${ask(confirm)}`, allowResourceChanges ? { allow_resource_changes: true } : {}),
  /** The resources of one app, or of every app when none is named. */
  resources: (appId?: number) =>
    request<AppResource[]>('GET', appId === undefined ? '/api/resources' : `/api/apps/${appId}/resources`),
  attachments: () => request<Attachment[]>('GET', '/api/attachments'),
  query: (appId: number, name: string, sql: string, write: boolean) =>
    request<QueryResult>('POST', `/api/apps/${appId}/data/${encodeURIComponent(name)}/query`, { sql, write }),
  browse: (appId: number, name: string, params: Record<string, string | number>) =>
    request<DataView>('GET', `/api/apps/${appId}/data/${encodeURIComponent(name)}?${new URLSearchParams(Object.entries(params).map(([k, v]) => [k, String(v)]))}`),
  checkResources: (appId: number) => request<AppResource[]>('POST', `/api/apps/${appId}/resources/check`, {}),
  destroyResource: (app: string, name: string) =>
    request<void>('DELETE', `/api/resources/${app}/${name}?confirm=${encodeURIComponent(`${app}/${name}`)}`),
  resourceExportUrl: (app: string, name: string) => `/api/resources/${app}/${name}/terraform`,
  appStatus: (id: number) => request<AppWorkloads>('GET', `/api/apps/${id}/status`),
  releases: (id: number) => request<Release[]>('GET', `/api/apps/${id}/releases`),
  rollback: (id: number, release: number, confirm?: string) =>
    request<Job>('POST', `/api/apps/${id}/releases/${release}/rollback${ask(confirm)}`, {}),
  hook: (id: number) => request<Hook>('GET', `/api/apps/${id}/hook`),
  rotateHook: (id: number) => request<Hook>('POST', `/api/apps/${id}/hook`, {}),
  rotateHookSecret: (id: number) => request<Hook>('POST', `/api/apps/${id}/hook/secret`, {}),
  setHookSigned: (id: number, requireSigned: boolean) => request<Hook>('PUT', `/api/apps/${id}/hook`, { require_signed: requireSigned }),
  appPods: (id: number) => request<AppPods>('GET', `/api/apps/${id}/pods`),
  appLogs: (id: number, pod: string, container: string, tail: number, previous: boolean) =>
    request<{ log: string }>(
      'GET',
      `/api/apps/${id}/logs?${new URLSearchParams({ pod, container, tail: String(tail), previous: String(previous) })}`,
    ),
  backups: (id: number) => request<Backups>('GET', `/api/apps/${id}/backups`),
  backupNow: (id: number, attachment: string) =>
    request<Job>('POST', `/api/apps/${id}/backups`, { attachment }),
  verifyBackup: (id: number, attachment: string, offsite: boolean) =>
    request<Job>('POST', `/api/apps/${id}/backups/verify`, { attachment, offsite }),
  restoreBackup: (id: number, attachment: string, file: string, confirm?: string) =>
    request<Job>('POST', `/api/apps/${id}/backups/restore${ask(confirm)}`, { attachment, file }),
  /** destroyResources is the app's name, to destroy its cloud resources with it. */
  deleteApp: (id: number, confirm?: string, destroyResources?: string) => {
    const q = new URLSearchParams()
    if (confirm) q.set('confirm', confirm)
    if (destroyResources) q.set('destroy_resources', destroyResources)
    return request<void>('DELETE', `/api/apps/${id}${q.size ? `?${q}` : ''}`)
  },
}
