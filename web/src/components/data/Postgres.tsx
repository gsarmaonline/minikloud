import {
  Alert, Badge, Button, Card, Code, Group, Loader, ScrollArea, SegmentedControl, SimpleGrid, Stack, Switch, Table, Tabs, Text,
  Textarea, Tooltip,
} from '@mantine/core'
import { IconArrowLeft, IconPlayerPlay } from '@tabler/icons-react'
import { useState } from 'react'
import { useSearchParams } from 'react-router'

import type { PgMeta, PgStats, QueryResult } from '../../api'
import { useApp, useBrowse, useRunQuery } from '../../apps'
import { formatRelative } from '../../format'
import { Reading, size } from './shared'

const num = (n: number | null | undefined) => (n === null || n === undefined ? '–' : n.toLocaleString())

/** Share of reads served from memory, as a percentage. */
function hitRatio(hit: number | null | undefined, read: number | null | undefined) {
  const h = hit ?? 0
  const total = h + (read ?? 0)
  return total === 0 ? null : (h / total) * 100
}

const pct = (n: number | null) => (n === null ? '–' : `${n.toFixed(n >= 99.95 || n === 0 ? 0 : 1)}%`)

function Fact({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return (
    <Card withBorder padding="sm">
      <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
        {label}
      </Text>
      <Text fw={600} size="lg">
        {value}
      </Text>
      {hint && (
        <Text size="xs" c="dimmed">
          {hint}
        </Text>
      )}
    </Card>
  )
}

function Cells({ rows, columns }: { rows: (string | null)[][]; columns: string[] }) {
  return (
    <ScrollArea>
      <Table striped verticalSpacing={4} horizontalSpacing="md" fz="sm">
        <Table.Thead>
          <Table.Tr>
            {columns.map((c, i) => (
              <Table.Th key={i}>{c}</Table.Th>
            ))}
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {rows.map((r, i) => (
            <Table.Tr key={i}>
              {r.map((c, j) => (
                <Table.Td key={j} style={{ maxWidth: 360, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={c ?? undefined}>
                  {c === null ? (
                    <Text span c="dimmed" fs="italic">
                      null
                    </Text>
                  ) : (
                    c
                  )}
                </Table.Td>
              ))}
            </Table.Tr>
          ))}
          {rows.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={Math.max(columns.length, 1)} c="dimmed">
                No rows.
              </Table.Td>
            </Table.Tr>
          )}
        </Table.Tbody>
      </Table>
    </ScrollArea>
  )
}

/** A Postgres database: its tables and how they are used, and a place to run statements. */
export function Postgres({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const view = p.get('view') === 'query' ? 'query' : 'tables'
  return (
    <Stack gap="md">
      <SegmentedControl
        w="fit-content"
        value={view}
        onChange={(v) => setP(v === 'query' ? { view: 'query' } : {}, { replace: true })}
        data={[
          { value: 'tables', label: 'Tables' },
          { value: 'query', label: 'Query' },
        ]}
      />
      {view === 'tables' ? <Tables id={id} name={name} /> : <Query id={id} name={name} />}
    </Stack>
  )
}

function DatabaseStats({ s }: { s: PgStats }) {
  const cache = hitRatio(s.blks_hit, s.blks_read)
  return (
    <Stack gap="xs">
      <SimpleGrid cols={{ base: 2, sm: 3, lg: 6 }} spacing="sm">
        <Fact label="Size" value={size(s.size)} />
        <Fact label="Connections" value={`${s.connections} / ${s.max_connections}`} />
        <Fact label="Cache hit" value={pct(cache)} hint={cache !== null && cache < 90 ? 'Low: reads go to disk' : 'Reads served from memory'} />
        <Fact label="Commits" value={num(s.commits)} hint={`${num(s.rollbacks)} rolled back`} />
        <Fact label="Deadlocks" value={num(s.deadlocks)} />
        <Fact label="Temp files" value={size(s.temp_bytes)} hint="Sorts that spilled to disk" />
      </SimpleGrid>
      <Text size="xs" c="dimmed">
        {s.version.split(' on ')[0]}
        {s.since ? `. Counted since ${new Date(s.since).toLocaleString()}.` : '.'}
      </Text>
    </Stack>
  )
}

function Tables({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const table = p.get('table') ?? ''
  const offset = Number(p.get('offset') ?? 0)
  const q = useBrowse(id, name, table ? { table, offset, limit: 50 } : {})
  const set = (t: string, o = 0) => setP(t ? { table: t, offset: String(o) } : {}, { replace: true })

  if (!table) {
    return (
      <Stack gap="md">
        <Reading q={q} />
        {q.data?.pg_stats && <DatabaseStats s={q.data.pg_stats} />}
        {q.data?.tables && (
          <Card withBorder padding={0}>
            <ScrollArea>
              <Table highlightOnHover verticalSpacing="sm" horizontalSpacing="md">
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th>Table</Table.Th>
                    <Table.Th ta="right">Rows (estimate)</Table.Th>
                    <Table.Th ta="right">Size</Table.Th>
                    <Table.Th ta="right">Indexes</Table.Th>
                    <Table.Th ta="right">
                      <Tooltip label="Reads of the whole table since the statistics began. Many on a big table means an index is missing.">
                        <span>Table scans</span>
                      </Tooltip>
                    </Table.Th>
                    <Table.Th ta="right">
                      <Tooltip label="Reads that used an index">
                        <span>Index scans</span>
                      </Tooltip>
                    </Table.Th>
                    <Table.Th ta="right">
                      <Tooltip label="Rows deleted or replaced that are not cleaned up yet">
                        <span>Dead rows</span>
                      </Tooltip>
                    </Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {q.data.tables.map((t) => (
                    <Table.Tr key={`${t.schema}.${t.name}`} style={{ cursor: 'pointer' }} onClick={() => set(`${t.schema}.${t.name}`)}>
                      <Table.Td fw={500}>{t.schema === 'public' ? t.name : `${t.schema}.${t.name}`}</Table.Td>
                      <Table.Td ta="right">{t.rows.toLocaleString()}</Table.Td>
                      <Table.Td ta="right">{size(t.bytes)}</Table.Td>
                      <Table.Td ta="right">{t.indexes}</Table.Td>
                      <Table.Td ta="right">{t.seq_scan.toLocaleString()}</Table.Td>
                      <Table.Td ta="right">{t.idx_scan.toLocaleString()}</Table.Td>
                      <Table.Td ta="right">{t.dead.toLocaleString()}</Table.Td>
                    </Table.Tr>
                  ))}
                  {q.data.tables.length === 0 && (
                    <Table.Tr>
                      <Table.Td colSpan={7} c="dimmed">
                        No tables.
                      </Table.Td>
                    </Table.Tr>
                  )}
                </Table.Tbody>
              </Table>
            </ScrollArea>
          </Card>
        )}
      </Stack>
    )
  }
  return (
    <Stack gap="xs">
      <Group>
        <Button variant="subtle" size="compact-sm" leftSection={<IconArrowLeft size={14} />} onClick={() => set('')}>
          Tables
        </Button>
        <Text fw={600}>{table}</Text>
        {q.data?.meta && <Badge variant="light" color="gray">{q.data.meta.stats.kind === 'v' ? 'view' : q.data.meta.stats.kind === 'm' ? 'materialized view' : 'table'}</Badge>}
      </Group>
      <Reading q={q} />
      {q.data?.columns && (
        <Tabs defaultValue="rows" keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="rows">Rows</Tabs.Tab>
            <Tabs.Tab value="structure">Structure and usage</Tabs.Tab>
          </Tabs.List>
          <Tabs.Panel value="rows" pt="sm">
            <Card withBorder padding={0}>
              <Cells rows={q.data.rows ?? []} columns={q.data.columns} />
            </Card>
            <Group justify="flex-end" mt="xs">
              <Button variant="default" size="xs" disabled={offset === 0} onClick={() => set(table, Math.max(0, offset - 50))}>
                Previous
              </Button>
              <Text size="sm" c="dimmed">
                rows {offset + 1}–{offset + (q.data.rows?.length ?? 0)}
              </Text>
              <Button variant="default" size="xs" disabled={!q.data.has_more} onClick={() => set(table, offset + 50)}>
                Next
              </Button>
            </Group>
          </Tabs.Panel>
          <Tabs.Panel value="structure" pt="sm">
            {q.data.meta && <Structure meta={q.data.meta} />}
          </Tabs.Panel>
        </Tabs>
      )}
    </Stack>
  )
}

function Structure({ meta }: { meta: PgMeta }) {
  const st = meta.stats
  const cache = hitRatio(st.heap_blks_hit, st.heap_blks_read)
  const idxCache = hitRatio(st.idx_blks_hit, st.idx_blks_read)
  const scans = (st.seq_scan ?? 0) + (st.idx_scan ?? 0)
  const idxShare = scans === 0 ? null : ((st.idx_scan ?? 0) / scans) * 100
  const counted = st.seq_scan !== null
  return (
    <Stack gap="md">
      <SimpleGrid cols={{ base: 2, sm: 3, lg: 6 }} spacing="sm">
        <Fact label="Size" value={size(st.total_bytes ?? 0)} hint={`${size(st.table_bytes ?? 0)} data, ${size(st.index_bytes ?? 0)} indexes`} />
        {counted && (
          <>
            <Fact label="Live rows" value={num(st.live)} hint={`${num(st.dead)} dead`} />
            <Fact label="Read by index" value={pct(idxShare)} hint={`${num(st.idx_scan)} index scans, ${num(st.seq_scan)} table scans`} />
            <Fact label="Table cache hit" value={pct(cache)} hint={`${num(st.heap_blks_hit)} hits, ${num(st.heap_blks_read)} from disk`} />
            <Fact label="Index cache hit" value={pct(idxCache)} hint={`${num(st.idx_blks_hit)} hits, ${num(st.idx_blks_read)} from disk`} />
            <Fact label="Writes" value={num((st.inserts ?? 0) + (st.updates ?? 0) + (st.deletes ?? 0))} hint={`${num(st.inserts)} in, ${num(st.updates)} updated, ${num(st.deletes)} deleted`} />
          </>
        )}
      </SimpleGrid>
      {counted && (
        <Text size="xs" c="dimmed">
          Vacuumed {st.last_vacuum ? formatRelative(st.last_vacuum) : 'never'}. Analyzed {st.last_analyze ? formatRelative(st.last_analyze) : 'never'}.
          Counters begin when the database started or its statistics were reset.
        </Text>
      )}

      <Card withBorder padding={0}>
        <Text fw={600} p="md" pb="xs">
          Columns
        </Text>
        <ScrollArea>
          <Table verticalSpacing={4} horizontalSpacing="md" fz="sm">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Type</Table.Th>
                <Table.Th>Null</Table.Th>
                <Table.Th>Default</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {meta.columns.map((c) => (
                <Table.Tr key={c.name}>
                  <Table.Td fw={500}>{c.name}</Table.Td>
                  <Table.Td ff="monospace">{c.type}</Table.Td>
                  <Table.Td c={c.nullable ? undefined : 'dimmed'}>{c.nullable ? 'yes' : 'not null'}</Table.Td>
                  <Table.Td ff="monospace" c="dimmed">{c.default ?? ''}</Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </ScrollArea>
      </Card>

      <Card withBorder padding={0}>
        <Text fw={600} p="md" pb="xs">
          Indexes
        </Text>
        {meta.indexes.length === 0 ? (
          <Text c="dimmed" size="sm" px="md" pb="md">
            None.{counted && (st.seq_scan ?? 0) > 100 ? ' This table is often read whole: an index on the column it is searched by would help.' : ''}
          </Text>
        ) : (
          <ScrollArea>
            <Table verticalSpacing={6} horizontalSpacing="md" fz="sm">
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Index</Table.Th>
                  <Table.Th>Definition</Table.Th>
                  <Table.Th ta="right">Size</Table.Th>
                  <Table.Th ta="right">Scans</Table.Th>
                  <Table.Th ta="right">Rows read</Table.Th>
                  <Table.Th ta="right">Cache hit</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {meta.indexes.map((i) => (
                  <Table.Tr key={i.name}>
                    <Table.Td>
                      <Group gap={6} wrap="nowrap">
                        <Text fw={500} size="sm">{i.name}</Text>
                        {i.primary && <Badge size="xs" variant="light">primary</Badge>}
                        {i.unique && !i.primary && <Badge size="xs" variant="light" color="gray">unique</Badge>}
                        {!i.valid && <Badge size="xs" color="red" variant="light">invalid</Badge>}
                        {i.scans === 0 && !i.unique && (
                          <Tooltip label="Never used since the statistics began. It slows writes and takes space: a candidate to drop.">
                            <Badge size="xs" color="orange" variant="light">unused</Badge>
                          </Tooltip>
                        )}
                      </Group>
                    </Table.Td>
                    <Table.Td>
                      <Code>{i.def.replace(/^CREATE (UNIQUE )?INDEX \S+ ON (\S+ )?/, '')}</Code>
                    </Table.Td>
                    <Table.Td ta="right">{size(i.bytes)}</Table.Td>
                    <Table.Td ta="right">{num(i.scans)}</Table.Td>
                    <Table.Td ta="right">{num(i.tup_read)}</Table.Td>
                    <Table.Td ta="right">{pct(hitRatio(i.blks_hit, i.blks_read))}</Table.Td>
                  </Table.Tr>
                ))}
              </Table.Tbody>
            </Table>
          </ScrollArea>
        )}
      </Card>

      {meta.constraints.length > 0 && (
        <Card withBorder padding={0}>
          <Text fw={600} p="md" pb="xs">
            Constraints
          </Text>
          <Table verticalSpacing={4} horizontalSpacing="md" fz="sm">
            <Table.Tbody>
              {meta.constraints.map((c) => (
                <Table.Tr key={c.name}>
                  <Table.Td fw={500}>{c.name}</Table.Td>
                  <Table.Td c="dimmed">{{ p: 'primary key', f: 'foreign key', u: 'unique', c: 'check', x: 'exclusion' }[c.type] ?? c.type}</Table.Td>
                  <Table.Td ff="monospace">{c.def}</Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Card>
      )}
    </Stack>
  )
}

function Query({ id, name }: { id: number; name: string }) {
  const { data: app } = useApp(id)
  const [sql, setSql] = useState('select * from information_schema.tables limit 20;')
  const [write, setWrite] = useState(false)
  const run = useRunQuery(id, name)
  const protectedEnv = !!app?.protected
  const exec = () => {
    if (sql.trim() && !run.isPending) run.mutate({ sql, write: write && !protectedEnv })
  }
  const res: QueryResult | undefined = run.data

  return (
    <Stack gap="xs">
      <Textarea
        autosize
        minRows={6}
        maxRows={20}
        ff="monospace"
        spellCheck={false}
        value={sql}
        onChange={(e) => setSql(e.currentTarget.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
            e.preventDefault()
            exec()
          }
        }}
        styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)' } }}
        placeholder="select …"
      />
      <Group justify="space-between">
        <Group gap="md">
          <Button leftSection={<IconPlayerPlay size={16} />} onClick={exec} loading={run.isPending} disabled={!sql.trim()}>
            Run
          </Button>
          <Text size="xs" c="dimmed">
            Ctrl or ⌘ + Enter
          </Text>
        </Group>
        <Tooltip label="This environment is protected: its data is read here, never changed." disabled={!protectedEnv}>
          <div>
            <Switch
              label="Allow changes"
              color="orange"
              checked={write && !protectedEnv}
              disabled={protectedEnv}
              onChange={(e) => setWrite(e.currentTarget.checked)}
            />
          </div>
        </Tooltip>
      </Group>
      {write && !protectedEnv && (
        <Alert color="orange" variant="light">
          Changes allowed: INSERT, UPDATE, DELETE and schema changes run for real and are not undone. Each statement is committed at once.
        </Alert>
      )}
      {run.isError && <Alert color="red">{run.error.message}</Alert>}
      {run.isPending && <Loader size="sm" />}
      {res?.error && (
        <Alert color="red" variant="light" title="The database refused it">
          <Text size="sm" ff="monospace" style={{ whiteSpace: 'pre-wrap' }}>
            {res.error}
          </Text>
        </Alert>
      )}
      {res && !res.error && (
        <Stack gap={4}>
          <Text size="xs" c="dimmed">
            {res.columns ? `${res.rows?.length ?? 0} ${res.rows?.length === 1 ? 'row' : 'rows'}` : 'Done'} in {res.ms} ms
            {res.truncated ? '. More rows than this were returned: narrow the query or add a limit.' : ''}
          </Text>
          {res.columns ? (
            <Card withBorder padding={0}>
              <Cells rows={res.rows ?? []} columns={res.columns} />
            </Card>
          ) : (
            <Code block>{res.text || 'Done. The statement returned nothing.'}</Code>
          )}
        </Stack>
      )}
      <Text size="xs" c="dimmed">
        A statement is stopped after 15 seconds and shows at most 500 rows. Without “Allow changes” the session is read only, which prevents mistakes;
        it is not a lock against a statement that switches that off.
      </Text>
    </Stack>
  )
}
