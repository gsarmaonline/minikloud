export function formatMemory(mb?: number) {
  if (!mb) return undefined
  return mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${mb} MB`
}

export function formatDisk(freeMb?: number, totalMb?: number) {
  if (!totalMb) return undefined
  const gb = (mb: number) => `${Math.round(mb / 1024)} GB`
  return `${gb(freeMb ?? 0)} free of ${gb(totalMb)}`
}

export function formatBytes(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(1)} GB`
}

export function formatUptime(s?: number) {
  if (!s) return undefined
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

export function formatRelative(iso: string | null) {
  if (!iso) return 'never'
  const secs = Math.round((Date.now() - new Date(iso).getTime()) / 1000)
  if (secs < 60) return 'just now'
  if (secs < 3600) return `${Math.floor(secs / 60)} min ago`
  if (secs < 86400) return `${Math.floor(secs / 3600)} h ago`
  return new Date(iso).toLocaleString()
}

export function formatCpu(milli?: number) {
  if (milli === undefined) return '–'
  return milli >= 1000 ? `${(milli / 1000).toFixed(1)} cores` : `${milli}m`
}

export function formatMemoryBytes(n?: number) {
  return n === undefined ? '–' : formatBytes(n)
}
