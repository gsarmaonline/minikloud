import { Badge, Button, Card, Group, Table, Text } from '@mantine/core'
import { IconEye } from '@tabler/icons-react'
import { Link } from 'react-router'

import type { App } from '../../api'
import { useAttachments } from '../../apps'

/** The databases, caches and buckets that run in the app's cluster. */
export function AttachmentsCard({ app }: { app: App }) {
  const mine = useAttachments().data?.filter((a) => a.app_id === app.id) ?? []
  if (mine.length === 0) return null
  return (
    <Card withBorder padding={0}>
      <Group p="md">
        <Text fw={600}>Running in the cluster</Text>
      </Group>
      <Table verticalSpacing="sm" horizontalSpacing="md">
        <Table.Tbody>
          {mine.map((a) => (
            <Table.Tr key={a.name}>
              <Table.Td fw={500}>{a.name}</Table.Td>
              <Table.Td>
                <Badge variant="light">{a.version ? `${a.engine} ${a.version}` : a.engine}</Badge>
              </Table.Td>
              <Table.Td ta="right">
                <Button component={Link} to={`/apps/${app.id}/data/${a.name}`} size="xs" variant="default" leftSection={<IconEye size={14} />}>
                  Browse
                </Button>
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Card>
  )
}
