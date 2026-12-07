import { Badge, Loader } from '@mantine/core'

import type { AppStatus } from '../../api'

const colors: Record<AppStatus, string> = { draft: 'gray', deploying: 'blue', deployed: 'green', failed: 'red' }

export function AppStatusBadge({ status }: { status: AppStatus }) {
  return (
    <Badge
      color={colors[status]}
      variant="light"
      leftSection={status === 'deploying' ? <Loader size={10} color="blue" /> : undefined}
    >
      {status}
    </Badge>
  )
}
