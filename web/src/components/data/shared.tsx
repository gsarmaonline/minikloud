import { Alert, Loader } from '@mantine/core'

import type { DataView } from '../../api'

export const size = (n: number) =>
  n < 1024
    ? `${n} B`
    : n < 1048576
      ? `${(n / 1024).toFixed(1)} KB`
      : n < 1073741824
        ? `${(n / 1048576).toFixed(1)} MB`
        : `${(n / 1073741824).toFixed(2)} GB`

export function Reading({ q }: { q: { isPending: boolean; data?: DataView } }) {
  if (q.isPending) return <Loader />
  if (q.data?.error) return <Alert color="orange">{q.data.error}</Alert>
  return null
}
