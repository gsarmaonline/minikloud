import type { App, AppStatus } from './api'

/** An app and the deployments of it: one for each environment, or the single plain app. */
export type AppGroup = {
  /** What the app is called: its base for a deployment in an environment. */
  name: string
  apps: App[]
  /** The deployments are in environments. */
  environments: boolean
}

export const appName = (a: App) => a.base ?? a.name

/** A deployment's name for a list: "hello · prod", or the app's name when it is in no environment. */
export const appLabel = (a: App) => (a.environment ? `${appName(a)} · ${a.environment}` : a.name)

export function groupApps(apps: App[]): AppGroup[] {
  const groups = new Map<string, AppGroup>()
  for (const a of apps) {
    const key = a.environment ? `base:${appName(a)}` : `app:${a.id}`
    const g = groups.get(key) ?? { name: appName(a), apps: [], environments: !!a.environment }
    g.apps.push(a)
    groups.set(key, g)
  }
  return [...groups.values()].sort((a, b) => a.name.localeCompare(b.name))
}

const worst: AppStatus[] = ['failed', 'deploying', 'draft', 'deployed']

/** The status of the least healthy deployment. */
export function groupStatus(apps: App[]): AppStatus {
  return worst.find((s) => apps.some((a) => a.status === s)) ?? 'draft'
}

export function latestDeploy(apps: App[]): string | null {
  const times = apps.map((a) => a.deployed_at).filter((t): t is string => !!t)
  return times.length ? times.reduce((a, b) => (new Date(a) > new Date(b) ? a : b)) : null
}

export const statusColor: Record<AppStatus, string> = { draft: 'gray', deploying: 'blue', deployed: 'green', failed: 'red' }
