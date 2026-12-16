import { ActionIcon, Badge, Button, Card, Group, Table, Text, Tooltip } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { IconCloudDownload, IconRefresh, IconX } from '@tabler/icons-react'

import type { CloudImport } from '../../api'
import { formatRelative } from '../../format'
import { useForgetImport, useImports, useRefreshImports } from '../../imports'
import { ImportModal } from './ImportModal'

const ACCESS: Record<string, string> = {
  blocked: 'green',
  public: 'red',
  'not blocked': 'yellow',
  unknown: 'gray',
}

function State({ item }: { item: CloudImport }) {
  if (item.status === 'ok')
    return (
      <Text size="sm" c="dimmed">
        checked {formatRelative(item.synced_at)}
      </Text>
    )
  return (
    <Tooltip label={item.message} multiline maw={360}>
      <Badge variant="light" color={item.status === 'missing' ? 'red' : 'yellow'}>
        {item.status === 'missing' ? 'gone from the account' : 'could not check'}
      </Badge>
    </Tooltip>
  )
}

/** Buckets that exist in a cloud account and were imported to be shown here. */
export function ImportedBuckets() {
  const imports = useImports('bucket')
  const refresh = useRefreshImports('bucket')
  const forget = useForgetImport('bucket')
  const [opened, modal] = useDisclosure(false)
  const items = imports.data ?? []

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <Group gap="xs">
          <Text fw={600}>Imported buckets</Text>
          {items.length > 0 && <Badge variant="light">{items.length}</Badge>}
        </Group>
        <Group gap="xs">
          {items.length > 0 && (
            <Button variant="default" size="xs" leftSection={<IconRefresh size={14} />} loading={refresh.isPending} onClick={() => refresh.mutate()}>
              Refresh
            </Button>
          )}
          <Button variant="light" size="xs" leftSection={<IconCloudDownload size={14} />} onClick={modal.open}>
            Import from cloud
          </Button>
        </Group>
      </Group>
      {items.length > 0 ? (
        <Table.ScrollContainer minWidth={720}>
          <Table verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Account</Table.Th>
                <Table.Th>Region</Table.Th>
                <Table.Th>Public access</Table.Th>
                <Table.Th>Tags</Table.Th>
                <Table.Th>State</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {items.map((b) => (
                <Table.Tr key={b.id}>
                  <Table.Td fw={500}>{b.name}</Table.Td>
                  <Table.Td>
                    <Badge variant="light" tt="none">
                      {b.account} · external
                    </Badge>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {b.region}
                    </Text>
                  </Table.Td>
                  <Table.Td>
                    {b.details.public_access && (
                      <Badge variant="outline" color={ACCESS[b.details.public_access] ?? 'gray'}>
                        {b.details.public_access}
                      </Badge>
                    )}
                  </Table.Td>
                  <Table.Td>
                    <Group gap={4}>
                      {Object.entries(b.tags).map(([k, v]) => (
                        <Badge key={k} variant="light" color="gray" tt="none">
                          {k}={v}
                        </Badge>
                      ))}
                    </Group>
                  </Table.Td>
                  <Table.Td>
                    <State item={b} />
                  </Table.Td>
                  <Table.Td>
                    <Tooltip label="Remove from minikloud. The bucket is not touched.">
                      <ActionIcon variant="subtle" color="gray" aria-label={`Remove ${b.name} from minikloud`}
                        onClick={() => window.confirm(`Remove ${b.name} from minikloud? The bucket itself is not touched, and you can import it again.`) && forget.mutate(b.id)}>
                        <IconX size={16} />
                      </ActionIcon>
                    </Tooltip>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      ) : (
        <Text size="sm" c="dimmed" px="md" pb="md">
          None. Import the S3 buckets you already have to see them here. A read-only cloud account is enough.
        </Text>
      )}
      <ImportModal kind="bucket" what="buckets" providers={['aws']} opened={opened} onClose={modal.close} />
    </Card>
  )
}
