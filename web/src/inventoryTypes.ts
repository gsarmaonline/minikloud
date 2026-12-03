import {
  IconBolt,
  IconBucket,
  IconBox,
  IconBoxMultiple,
  IconContainer,
  IconDatabase,
  IconDatabaseCog,
  IconNetwork,
  IconPackage,
  IconQuestionMark,
  IconServer,
  IconServer2,
  IconShield,
  IconSitemap,
  IconStack2,
  type Icon,
} from '@tabler/icons-react'

export interface TypeMeta {
  label: string
  icon: Icon
  color: string
}

// Keep in sync with the type constants in internal/inventory/inventory.go.
export const typeMeta: Record<string, TypeMeta> = {
  'ec2:vpc': { label: 'VPC', icon: IconNetwork, color: 'blue' },
  'ec2:subnet': { label: 'Subnet', icon: IconSitemap, color: 'cyan' },
  'ec2:security-group': { label: 'Security Group', icon: IconShield, color: 'gray' },
  'ec2:instance': { label: 'EC2 Instance', icon: IconServer, color: 'orange' },
  'eks:cluster': { label: 'EKS Cluster', icon: IconContainer, color: 'indigo' },
  'eks:nodegroup': { label: 'EKS Node Group', icon: IconServer2, color: 'violet' },
  'k8s:namespace': { label: 'Namespace', icon: IconBoxMultiple, color: 'teal' },
  'k8s:deployment': { label: 'Deployment', icon: IconPackage, color: 'lime' },
  'rds:db-instance': { label: 'RDS Instance', icon: IconDatabase, color: 'grape' },
  'rds:db-cluster': { label: 'RDS Cluster', icon: IconDatabaseCog, color: 'pink' },
  'elasticache:cache-cluster': { label: 'Cache Cluster', icon: IconBolt, color: 'red' },
  'elasticache:replication-group': { label: 'Replication Group', icon: IconStack2, color: 'red' },
  'elasticache:serverless-cache': { label: 'Serverless Cache', icon: IconBox, color: 'red' },
  's3:bucket': { label: 'S3 Bucket', icon: IconBucket, color: 'green' },
}

export function metaFor(type: string): TypeMeta {
  return typeMeta[type] ?? { label: type, icon: IconQuestionMark, color: 'gray' }
}

export const services: { key: string; label: string }[] = [
  { key: 'ec2', label: 'EC2' },
  { key: 'eks', label: 'EKS' },
  { key: 'k8s', label: 'Kubernetes' },
  { key: 'rds', label: 'RDS' },
  { key: 's3', label: 'S3' },
  { key: 'elasticache', label: 'ElastiCache' },
]

const goodStates = new Set(['available', 'running', 'active', 'Active', 'ACTIVE', 'in-use'])
const badStates = new Set(['failed', 'FAILED', 'DEGRADED', 'CREATE_FAILED', 'DELETE_FAILED', 'stopped', 'incompatible-network', 'inaccessible-encryption-credentials'])

export function stateColor(state: string): string {
  if (!state) return 'gray'
  if (goodStates.has(state)) return 'green'
  if (badStates.has(state)) return 'red'
  return 'yellow'
}
