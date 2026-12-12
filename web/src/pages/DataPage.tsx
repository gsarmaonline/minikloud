import {
  Alert, Anchor, Badge, Breadcrumbs, Button, Card, Code, Group, Loader, ScrollArea, Stack, Table, Tabs, Text, TextInput, Title,
} from '@mantine/core'
import { IconArrowLeft, IconFolder, IconFile } from '@tabler/icons-react'
import { useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'

import type { DataView } from '../api'
import { useApp, useAttachments, useBrowse } from '../apps'
import { DATA_CHARTS, UsagePanel } from '../components/metrics/UsagePanel'

const size = (n: number) =>
  n < 1024 ? `${n} B` : n < 1048576 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1048576).toFixed(1)} MB`

/** Reads what a database, cache or bucket holds. It never changes anything. */
export function DataPage() {
  const id = Number(useParams().id)
  const name = useParams().name ?? ''
  const { data: app } = useApp(id)
  const engine = useEngine(id, name)
  const [p, setP] = useSearchParams()
  const tab = p.get('tab') ?? 'contents'

  return (
    <Stack>
      <Anchor component={Link} to={`/apps/${id}?tab=storage`} size="sm">
        <Group gap={4}>
          <IconArrowLeft size={14} /> {app?.name ?? 'App'}
        </Group>
      </Anchor>
      <Group gap="sm">
        <Title order={2}>{name}</Title>
        {engine && <Badge variant="light">{engine}</Badge>}
        {app && (
          <Text c="dimmed">
            in{' '}
            <Anchor component={Link} to={`/apps/${id}`} c="dimmed" td="underline">
              {app.name}
            </Anchor>{' '}
            on{' '}
            <Anchor component={Link} to={`/clusters/${app.cluster_id}`} c="dimmed" td="underline">
              {app.cluster_name}
            </Anchor>
          </Text>
        )}
      </Group>
      <Text size="sm" c="dimmed">
        Read only. Nothing here changes the data.
      </Text>
      <Tabs value={tab} onChange={(v) => setP(v && v !== 'contents' ? { tab: v } : {}, { replace: true })} keepMounted={false}>
        <Tabs.List>
          <Tabs.Tab value="contents">Contents</Tabs.Tab>
          <Tabs.Tab value="usage">Usage</Tabs.Tab>
        </Tabs.List>
        <Tabs.Panel value="contents" pt="md">
          {engine === 'postgres' && <Postgres id={id} name={name} />}
          {engine === 'redis' && <Redis id={id} name={name} />}
          {engine === 's3' && <S3 id={id} name={name} />}
        </Tabs.Panel>
        <Tabs.Panel value="usage" pt="md">
          <UsagePanel subject={`attachment:${id}/${name}`} charts={DATA_CHARTS} />
        </Tabs.Panel>
      </Tabs>
      {app && engine === null && <Alert color="orange">This app has no data service called {name}.</Alert>}
    </Stack>
  )
}

function useEngine(id: number, name: string) {
  const { data } = useAttachments()
  if (!data) return undefined
  return data.find((a) => a.app_id === id && a.name === name)?.engine ?? null
}

function Reading({ q }: { q: { isPending: boolean; data?: DataView } }) {
  if (q.isPending) return <Loader />
  if (q.data?.error) return <Alert color="orange">{q.data.error}</Alert>
  return null
}

function Postgres({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const table = p.get('table') ?? ''
  const offset = Number(p.get('offset') ?? 0)
  const q = useBrowse(id, name, table ? { table, offset, limit: 50 } : {})
  const set = (t: string, o = 0) => setP(t ? { table: t, offset: String(o) } : {}, { replace: true })

  if (!table) {
    return (
      <Card withBorder padding={0}>
        <Reading q={q} />
        {q.data?.tables && (
          <Table highlightOnHover verticalSpacing="sm" horizontalSpacing="md">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Table</Table.Th>
                <Table.Th ta="right">Rows (estimate)</Table.Th>
                <Table.Th ta="right">Size</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {q.data.tables.map((t) => (
                <Table.Tr key={`${t.schema}.${t.name}`} style={{ cursor: 'pointer' }} onClick={() => set(`${t.schema}.${t.name}`)}>
                  <Table.Td fw={500}>{t.schema === 'public' ? t.name : `${t.schema}.${t.name}`}</Table.Td>
                  <Table.Td ta="right">{t.rows.toLocaleString()}</Table.Td>
                  <Table.Td ta="right">{size(t.bytes)}</Table.Td>
                </Table.Tr>
              ))}
              {q.data.tables.length === 0 && (
                <Table.Tr>
                  <Table.Td colSpan={3} c="dimmed">No tables.</Table.Td>
                </Table.Tr>
              )}
            </Table.Tbody>
          </Table>
        )}
      </Card>
    )
  }
  return (
    <Stack gap="xs">
      <Group>
        <Button variant="subtle" size="compact-sm" leftSection={<IconArrowLeft size={14} />} onClick={() => set('')}>
          Tables
        </Button>
        <Text fw={600}>{table}</Text>
      </Group>
      <Card withBorder padding={0}>
        <Reading q={q} />
        {q.data?.columns && (
          <ScrollArea>
            <Table striped verticalSpacing={4} horizontalSpacing="md" fz="sm">
              <Table.Thead>
                <Table.Tr>
                  {q.data.columns.map((c) => (
                    <Table.Th key={c}>{c}</Table.Th>
                  ))}
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {(q.data.rows ?? []).map((r, i) => (
                  <Table.Tr key={i}>
                    {r.map((c, j) => (
                      <Table.Td key={j} style={{ maxWidth: 360, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={c ?? undefined}>
                        {c === null ? <Text span c="dimmed" fs="italic">null</Text> : c}
                      </Table.Td>
                    ))}
                  </Table.Tr>
                ))}
                {(q.data.rows ?? []).length === 0 && (
                  <Table.Tr>
                    <Table.Td colSpan={q.data.columns.length} c="dimmed">No rows.</Table.Td>
                  </Table.Tr>
                )}
              </Table.Tbody>
            </Table>
          </ScrollArea>
        )}
      </Card>
      <Group justify="flex-end">
        <Button variant="default" size="xs" disabled={offset === 0} onClick={() => set(table, Math.max(0, offset - 50))}>
          Previous
        </Button>
        <Text size="sm" c="dimmed">rows {offset + 1}–{offset + (q.data?.rows?.length ?? 0)}</Text>
        <Button variant="default" size="xs" disabled={!q.data?.has_more} onClick={() => set(table, offset + 50)}>
          Next
        </Button>
      </Group>
    </Stack>
  )
}

function Redis({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const key = p.get('key') ?? ''
  const match = p.get('match') ?? ''
  const [text, setText] = useState(match)
  const [cursor, setCursor] = useState('')
  const [more, setMore] = useState<string[]>([])
  const keys = useBrowse(id, name, { match, cursor: '0' })
  const next = useBrowse(id, name, cursor ? { match, cursor } : { match, cursor: '0' })
  const value = useBrowse(id, name, key ? { key } : { match: '__none__', cursor: '0' })
  const first = keys.data?.keys ?? []
  const shown = [...first, ...more, ...(cursor ? (next.data?.keys ?? []) : [])]
  const nextCursor = cursor ? next.data?.cursor : keys.data?.cursor

  return (
    <Group align="flex-start" grow preventGrowOverflow={false} wrap="nowrap">
      <Card withBorder padding="sm" style={{ flex: '0 0 360px', maxWidth: 360 }}>
        <Stack gap="xs">
          <form
            onSubmit={(e) => {
              e.preventDefault()
              setMore([])
              setCursor('')
              setP(text ? { match: text } : {}, { replace: true })
            }}
          >
            <TextInput size="xs" placeholder="Key pattern, like user:*" value={text} onChange={(e) => setText(e.currentTarget.value)} />
          </form>
          <Reading q={keys} />
          {keys.data?.db_size !== undefined && (
            <Text size="xs" c="dimmed">
              {keys.data.db_size.toLocaleString()} keys in the database
            </Text>
          )}
          <ScrollArea h={420}>
            <Stack gap={2}>
              {shown.map((k) => (
                <Text key={k} size="sm" ff="monospace" p={4} bg={k === key ? 'var(--mantine-color-blue-light)' : undefined}
                  style={{ cursor: 'pointer', borderRadius: 4, wordBreak: 'break-all' }}
                  onClick={() => setP({ ...(match ? { match } : {}), key: k }, { replace: true })}>
                  {k}
                </Text>
              ))}
              {keys.data && shown.length === 0 && <Text size="sm" c="dimmed">No keys.</Text>}
            </Stack>
          </ScrollArea>
          {nextCursor && (
            <Button size="xs" variant="default" loading={next.isFetching}
              onClick={() => {
                if (cursor && next.data?.keys) setMore((m) => [...m, ...next.data!.keys!])
                setCursor(nextCursor)
              }}>
              Load more
            </Button>
          )}
        </Stack>
      </Card>
      <Card withBorder padding="md" style={{ flex: 1, minWidth: 0 }}>
        {!key && <Text c="dimmed" size="sm">Pick a key to see its value.</Text>}
        {key && <Reading q={value} />}
        {key && value.data?.key && <RedisValue k={value.data.key} />}
      </Card>
    </Group>
  )
}

function RedisValue({ k }: { k: NonNullable<DataView['key']> }) {
  const v = k.value
  return (
    <Stack gap="xs">
      <Text ff="monospace" fw={600} style={{ wordBreak: 'break-all' }}>{k.key}</Text>
      <Group gap="xs">
        <Badge variant="light">{k.type}</Badge>
        <Badge variant="outline" color="gray">{k.ttl < 0 ? 'no expiry' : `expires in ${k.ttl}s`}</Badge>
        <Badge variant="outline" color="gray">{k.type === 'string' ? `${size(k.size)}` : `${k.size.toLocaleString()} items`}</Badge>
      </Group>
      {k.cut && <Text size="xs" c="dimmed">Only the start is shown.</Text>}
      {typeof v === 'string' ? (
        <Code block>{v}</Code>
      ) : Array.isArray(v) && v.length > 0 && Array.isArray(v[0]) && v[0].length === 2 && (k.type === 'hash' || k.type === 'zset') ? (
        <Table verticalSpacing={4} fz="sm">
          <Table.Tbody>
            {(v as [unknown, unknown][]).map(([a, b], i) => (
              <Table.Tr key={i}>
                <Table.Td ff="monospace">{String(a)}</Table.Td>
                <Table.Td ff="monospace">{String(b)}</Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      ) : (
        <Code block>{JSON.stringify(v, null, 2)}</Code>
      )}
    </Stack>
  )
}

function S3({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const prefix = p.get('prefix') ?? ''
  const key = p.get('key') ?? ''
  const list = useBrowse(id, name, { prefix })
  const obj = useBrowse(id, name, key ? { key } : { prefix: '__none__' })
  const parts = prefix.split('/').filter(Boolean)
  const go = (pre: string) => setP(pre ? { prefix: pre } : {}, { replace: true })

  return (
    <Group align="flex-start" grow preventGrowOverflow={false} wrap="nowrap">
      <Card withBorder padding={0} style={{ flex: 1, minWidth: 0 }}>
        <Group p="sm">
          <Breadcrumbs separator="/">
            <Anchor size="sm" onClick={() => go('')}>{list.data?.bucket ?? 'bucket'}</Anchor>
            {parts.map((s, i) => (
              <Anchor key={i} size="sm" onClick={() => go(parts.slice(0, i + 1).join('/'))}>{s}</Anchor>
            ))}
          </Breadcrumbs>
        </Group>
        <Reading q={list} />
        {list.data && !list.data.error && (
          <Table highlightOnHover verticalSpacing="xs" horizontalSpacing="md">
            <Table.Tbody>
              {(list.data.objects ?? []).map((o) => (
                <Table.Tr key={o.name} style={{ cursor: 'pointer' }}
                  onClick={() => {
                    const full = [...parts, o.name].join('/')
                    if (o.dir) go(full)
                    else setP({ ...(prefix ? { prefix } : {}), key: full }, { replace: true })
                  }}>
                  <Table.Td>
                    <Group gap="xs" wrap="nowrap">
                      {o.dir ? <IconFolder size={16} /> : <IconFile size={16} />}
                      <Text size="sm">{o.name}</Text>
                    </Group>
                  </Table.Td>
                  <Table.Td ta="right" c="dimmed">{o.dir ? '' : size(o.size)}</Table.Td>
                </Table.Tr>
              ))}
              {(list.data.objects ?? []).length === 0 && (
                <Table.Tr><Table.Td c="dimmed">Empty.</Table.Td></Table.Tr>
              )}
            </Table.Tbody>
          </Table>
        )}
      </Card>
      {key && (
        <Card withBorder padding="md" style={{ flex: 1, minWidth: 0 }}>
          <Reading q={obj} />
          {obj.data?.object && (
            <Stack gap="xs">
              <Text ff="monospace" fw={600} style={{ wordBreak: 'break-all' }}>{obj.data.object.key}</Text>
              <Group gap="xs">
                <Badge variant="light">{size(obj.data.object.size)}</Badge>
                {obj.data.object.type && <Badge variant="outline" color="gray">{obj.data.object.type}</Badge>}
                {obj.data.object.modified && <Badge variant="outline" color="gray">{new Date(obj.data.object.modified).toLocaleString()}</Badge>}
              </Group>
              {obj.data.object.binary ? (
                <Text size="sm" c="dimmed">Not text, so there is nothing to show here.</Text>
              ) : (
                <>
                  {obj.data.object.cut && <Text size="xs" c="dimmed">Only the first 64 KB are shown.</Text>}
                  <Code block>{obj.data.object.text}</Code>
                </>
              )}
            </Stack>
          )}
        </Card>
      )}
    </Group>
  )
}
