export type ResourceKind = 'vpc' | 'subnet' | 'eks_cluster' | 'eks_nodegroup' | 'rds_instance'

export interface ResourceType {
  kind: ResourceKind
  label: string
  category: 'network' | 'compute' | 'database'
  description: string
}

async function getJSON<T>(path: string): Promise<T> {
  const res = await fetch(path)
  if (!res.ok) {
    throw new Error(`${path}: ${res.status} ${res.statusText}`)
  }
  return res.json() as Promise<T>
}

export const fetchResourceTypes = () => getJSON<ResourceType[]>('/api/resource-types')
