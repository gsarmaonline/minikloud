import { ActionIcon, Badge, Button, Card, Group, Table, Text, Tooltip } from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { IconCloudDownload, IconRefresh, IconX } from '@tabler/icons-react'
import { Link } from 'react-router'

import type { CloudImport, ImportKind } from '../../api'
import { formatRelative } from '../../format'
import { useForgetImport, useImports, useRefreshImports } from '../../imports'
import { ImportModal } from './ImportModal'

type Column = { label: string; key: string; colors?: Record<string, string> }

type Kind = {
  title: string
  /** Plural and singular, as they read in a sentence. */
  what: string
  one: string
  providers: string[]
  empty: string
  columns: Column[]
  /** Shown next to the title. */
  readOnly?: boolean
}

const KINDS: Record<ImportKind, Kind> = {
  bucket: {
    title: 'Imported buckets', what: 'buckets', one: 'bucket', providers: ['aws'],
    empty: 'Import the S3 buckets you already have to see them here.',
    columns: [{ label: 'Public access', key: 'public_access', colors: { blocked: 'green', public: 'red', 'not blocked': 'yellow', unknown: 'gray' } }],
  },
  database: {
    title: 'Imported databases', what: 'databases', one: 'database', providers: ['aws'],
    empty: 'Import the RDS databases you already have to see them here.',
    columns: [
      { label: 'Engine', key: 'engine' }, { label: 'Size', key: 'size' }, { label: 'Status', key: 'state' },
      { label: 'Endpoint', key: 'endpoint' }, { label: 'Backups', key: 'backups', colors: { off: 'red' } },
      { label: 'Public', key: 'publicly_accessible', colors: { yes: 'red' } },
    ],
  },
  cache: {
    title: 'Imported caches', what: 'caches', one: 'cache', providers: ['aws'],
    empty: 'Import the ElastiCache clusters you already have to see them here.',
    columns: [{ label: 'Engine', key: 'engine' }, { label: 'Size', key: 'size' }, { label: 'Status', key: 'state' }, { label: 'Endpoint', key: 'endpoint' }],
  },
  server: {
    title: 'Imported servers', what: 'servers', one: 'server', providers: ['aws', 'hetzner'], readOnly: true,
    empty: 'Import EC2 instances or Hetzner servers you already have to see them here. minikloud does not log in to them or change them.',
    columns: [{ label: 'Type', key: 'type' }, { label: 'Status', key: 'state' }, { label: 'Public IP', key: 'public_ip' }, { label: 'Private IP', key: 'private_ip' }],
  },
  cluster: {
    title: 'Imported clusters', what: 'clusters', one: 'cluster', providers: ['aws'], readOnly: true,
    empty: 'Import the EKS clusters you already have to see their nodes, apps and logs here. minikloud does not deploy to them or change them.',
    columns: [{ label: 'Version', key: 'version' }, { label: 'Status', key: 'state' }],
  },
  secret: {
    title: 'Imported secrets', what: 'secrets', one: 'secret', providers: ['aws'],
    empty: 'Import secrets from AWS Secrets Manager to see which ones exist. Only their names and dates are read, never their values.',
    columns: [{ label: 'Description', key: 'description' }, { label: 'Last changed', key: 'changed' }, { label: 'Rotation', key: 'rotation' }],
  },
}

export function ImportState({ item }: { item: CloudImport }) {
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

function Cell({ item, column }: { item: CloudImport; column: Column }) {
  const value = item.details[column.key]
  if (!value) return null
  const color = column.colors?.[value]
  return color ? (
    <Badge variant="outline" color={color}>
      {value}
    </Badge>
  ) : (
    <Text size="sm" style={{ overflowWrap: 'anywhere' }}>
      {value}
    </Text>
  )
}

/** Things of one kind that exist in a cloud account and were imported to be shown here. */
export function ImportedSection({ kind }: { kind: keyof typeof KINDS }) {
  const k = KINDS[kind]
  const imports = useImports(kind)
  const refresh = useRefreshImports(kind)
  const forget = useForgetImport(kind)
  const [opened, modal] = useDisclosure(false)
  const items = imports.data ?? []

  return (
    <Card withBorder padding={0}>
      <Group p="md" justify="space-between">
        <Group gap="xs">
          <Text fw={600}>{k.title}</Text>
          {items.length > 0 && <Badge variant="light">{items.length}</Badge>}
          {k.readOnly && items.length > 0 && (
            <Badge variant="light" color="gray">
              read-only
            </Badge>
          )}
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
        <Table.ScrollContainer minWidth={560 + k.columns.length * 120}>
          <Table verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Account</Table.Th>
                <Table.Th>Region</Table.Th>
                {k.columns.map((c) => (
                  <Table.Th key={c.key}>{c.label}</Table.Th>
                ))}
                <Table.Th>Tags</Table.Th>
                <Table.Th>State</Table.Th>
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {items.map((i) => (
                <Table.Tr key={i.id}>
                  <Table.Td fw={500}>
                    {kind === 'cluster' ? (
                      <Text component={Link} to={`/clusters/imported/${i.id}`} size="sm" fw={600}>
                        {i.name}
                      </Text>
                    ) : (
                      i.name
                    )}
                  </Table.Td>
                  <Table.Td>
                    <Badge variant="light" tt="none">
                      {i.account} · external
                    </Badge>
                  </Table.Td>
                  <Table.Td>
                    <Text size="sm" c="dimmed">
                      {i.region}
                    </Text>
                  </Table.Td>
                  {k.columns.map((c) => (
                    <Table.Td key={c.key}>
                      <Cell item={i} column={c} />
                    </Table.Td>
                  ))}
                  <Table.Td>
                    <Group gap={4}>
                      {Object.entries(i.tags).map(([key, v]) => (
                        <Badge key={key} variant="light" color="gray" tt="none">
                          {key}={v}
                        </Badge>
                      ))}
                    </Group>
                  </Table.Td>
                  <Table.Td>
                    <ImportState item={i} />
                  </Table.Td>
                  <Table.Td>
                    <Tooltip label={`Remove from minikloud. The ${k.one} is not touched.`}>
                      <ActionIcon variant="subtle" color="gray" aria-label={`Remove ${i.name} from minikloud`}
                        onClick={() => window.confirm(`Remove ${i.name} from minikloud? The ${k.one} itself is not touched, and you can import it again.`) && forget.mutate(i.id)}>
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
          None. {k.empty} A read-only cloud account is enough.
        </Text>
      )}
      <ImportModal kind={kind} what={k.what} providers={k.providers} opened={opened} onClose={modal.close} />
    </Card>
  )
}
