import {
  Alert, Badge, Card, Code, Collapse, Group, Loader, ScrollArea, SimpleGrid, Stack, Switch, Table, Tabs, Text, TextInput,
  Textarea, Tooltip, UnstyledButton, Button,
} from '@mantine/core'
import { IconChevronDown, IconChevronRight, IconPlayerPlay, IconSearch, IconTable } from '@tabler/icons-react'
import { useRef, useState } from 'react'
import { useParams, useSearchParams } from 'react-router'

import type { PgIndex, PgMeta, PgStats, PgTable, QueryResult } from '../../api'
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

const quoted = (t: { schema: string; name: string }) => `"${t.schema}"."${t.name}"`
const shown = (t: { schema: string; name: string }) => (t.schema === 'public' ? t.name : `${t.schema}.${t.name}`)

/**
 * A Postgres database in one view: the tables and their columns down the side to look at while a statement is
 * written, the editor and its result, the database's statistics, and the structure and use of the chosen table.
 */
export function Postgres({ id, name }: { id: number; name: string }) {
  const [p, setP] = useSearchParams()
  const table = p.get('table') ?? ''
  const tab = p.get('tab2') ?? 'result'
  const list = useBrowse(id, name, {})
  const run = useRunQuery(id, name)
  const [sql, setSql] = useState('')
  const [write, setWrite] = useState(false)
  const area = useRef<HTMLTextAreaElement>(null)
  const { data: app } = useApp(id)
  const protectedEnv = !!app?.protected

  const go = (t: string, tb?: string) => setP({ ...(t ? { table: t } : {}), ...(tb && tb !== 'result' ? { tab2: tb } : {}) }, { replace: true })
  const exec = (text = sql) => {
    if (text.trim() && !run.isPending) {
      run.mutate({ sql: text, write: write && !protectedEnv })
      go(table, 'result')
    }
  }
  /** Puts text in the editor where the cursor is. */
  const insert = (text: string) => {
    const el = area.current
    const at = el ? [el.selectionStart, el.selectionEnd] : [sql.length, sql.length]
    setSql(sql.slice(0, at[0]) + text + sql.slice(at[1]))
    requestAnimationFrame(() => {
      el?.focus()
      el?.setSelectionRange(at[0] + text.length, at[0] + text.length)
    })
  }
  const open = (t: PgTable) => {
    const text = `select * from ${quoted(t)} limit 100;`
    setSql(text)
    go(`${t.schema}.${t.name}`)
    exec(text)
  }

  return (
    <Group align="flex-start" wrap="nowrap" gap="md" style={{ flexWrap: 'wrap' }}>
      <Card withBorder padding={0} w={{ base: '100%', md: 280 }} style={{ flexShrink: 0 }}>
        <Sidebar list={list} selected={table} onOpen={open} onColumn={insert} onName={insert} />
      </Card>
      <Stack gap="xs" style={{ flex: 1, minWidth: 0 }}>
        <Textarea
          ref={area}
          autosize
          minRows={5}
          maxRows={18}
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
          placeholder={'select …   (pick a table on the left to start from it; click a column to add it here)'}
        />
        <Group justify="space-between">
          <Group gap="md">
            <Button leftSection={<IconPlayerPlay size={16} />} onClick={() => exec()} loading={run.isPending} disabled={!sql.trim()}>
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

        <Tabs value={tab} onChange={(v) => go(table, v ?? 'result')} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="result">Result</Tabs.Tab>
            {table && <Tabs.Tab value="table">{table.replace(/^public\./, '')}: structure and use</Tabs.Tab>}
            <Tabs.Tab value="indexes">Indexes</Tabs.Tab>
            <Tabs.Tab value="database">Database</Tabs.Tab>
          </Tabs.List>
          <Tabs.Panel value="result" pt="sm">
            <Result run={run} />
          </Tabs.Panel>
          {table && (
            <Tabs.Panel value="table" pt="sm">
              <TableDetails id={id} name={name} table={table} />
            </Tabs.Panel>
          )}
          <Tabs.Panel value="indexes" pt="sm">
            {list.data?.indexes ? <IndexesTab indexes={list.data.indexes} /> : <Reading q={list} />}
          </Tabs.Panel>
          <Tabs.Panel value="database" pt="sm">
            {list.data?.pg_stats ? <DatabaseStats s={list.data.pg_stats} /> : <Reading q={list} />}
            {list.data?.tables && <TableList tables={list.data.tables} onOpen={open} />}
          </Tabs.Panel>
        </Tabs>
        <Text size="xs" c="dimmed">
          A statement is stopped after 15 seconds and shows at most 500 rows. Without “Allow changes” the session is read only, which prevents
          mistakes; it is not a lock against a statement that switches that off.
        </Text>
      </Stack>
    </Group>
  )
}

function Sidebar({
  list, selected, onOpen, onColumn, onName,
}: {
  list: ReturnType<typeof useBrowse>
  selected: string
  onOpen: (t: PgTable) => void
  onColumn: (c: string) => void
  onName: (n: string) => void
}) {
  const [filter, setFilter] = useState('')
  const tables = (list.data?.tables ?? []).filter((t) => `${t.schema}.${t.name}`.toLowerCase().includes(filter.toLowerCase()))
  return (
    <Stack gap={0}>
      <TextInput
        m="xs"
        size="xs"
        placeholder="Find a table"
        leftSection={<IconSearch size={14} />}
        value={filter}
        onChange={(e) => setFilter(e.currentTarget.value)}
      />
      <ScrollArea.Autosize mah="calc(100vh - 340px)" mih={120}>
        {list.isPending && <Loader size="sm" m="md" />}
        {list.data?.error && (
          <Alert color="orange" m="xs">
            {list.data.error}
          </Alert>
        )}
        {tables.map((t) => (
          <TableEntry
            key={`${t.schema}.${t.name}`}
            t={t}
            id={`${t.schema}.${t.name}`}
            active={selected === `${t.schema}.${t.name}`}
            onOpen={onOpen}
            onColumn={onColumn}
            onName={onName}
          />
        ))}
        {list.data?.tables && tables.length === 0 && (
          <Text size="sm" c="dimmed" p="md">
            {filter ? 'No table matches.' : 'No tables.'}
          </Text>
        )}
      </ScrollArea.Autosize>
    </Stack>
  )
}

function TableEntry({
  t, active, onOpen, onColumn, onName,
}: {
  t: PgTable
  id: string
  active: boolean
  onOpen: (t: PgTable) => void
  onColumn: (c: string) => void
  onName: (n: string) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const { id: appId, name } = useParams()
  const cols = useBrowse(Number(appId), name ?? '', expanded ? { table: `${t.schema}.${t.name}`, offset: 0, limit: 1 } : { match: '__none__' })
  const columns = cols.data?.meta?.columns
  return (
    <div>
      <Group
        gap={4}
        wrap="nowrap"
        px="xs"
        py={4}
        style={{ background: active ? 'var(--mantine-primary-color-light)' : undefined }}
      >
        <UnstyledButton onClick={() => setExpanded(!expanded)} aria-label={expanded ? 'Hide columns' : 'Show columns'} style={{ display: 'flex' }}>
          {expanded ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />}
        </UnstyledButton>
        <UnstyledButton onClick={() => onOpen(t)} style={{ flex: 1, minWidth: 0 }} title={`Show the rows of ${shown(t)}`}>
          <Group gap={6} wrap="nowrap">
            <IconTable size={14} />
            <Text size="sm" fw={active ? 600 : 500} truncate>
              {shown(t)}
            </Text>
          </Group>
        </UnstyledButton>
        <Tooltip label="Add the name to the statement">
          <UnstyledButton onClick={() => onName(quoted(t))}>
            <Text size="xs" c="dimmed">
              {t.rows.toLocaleString()}
            </Text>
          </UnstyledButton>
        </Tooltip>
      </Group>
      <Collapse expanded={expanded}>
        <Stack gap={0} pl={34} pr="xs" pb={6}>
          {cols.isPending && expanded && <Loader size={12} />}
          {columns?.map((c) => (
            <UnstyledButton key={c.name} onClick={() => onColumn(`"${c.name}"`)} title="Add to the statement" py={1}>
              <Group gap={6} wrap="nowrap" justify="space-between">
                <Text size="xs" truncate>
                  {c.name}
                </Text>
                <Text size="xs" c="dimmed" truncate maw={110}>
                  {c.type}
                </Text>
              </Group>
            </UnstyledButton>
          ))}
        </Stack>
      </Collapse>
    </div>
  )
}

function TableList({ tables, onOpen }: { tables: PgTable[]; onOpen: (t: PgTable) => void }) {
  return (
    <Card withBorder padding={0} mt="md">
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
            {tables.map((t) => (
              <Table.Tr key={`${t.schema}.${t.name}`} style={{ cursor: 'pointer' }} onClick={() => onOpen(t)}>
                <Table.Td fw={500}>{shown(t)}</Table.Td>
                <Table.Td ta="right">{t.rows.toLocaleString()}</Table.Td>
                <Table.Td ta="right">{size(t.bytes)}</Table.Td>
                <Table.Td ta="right">{t.indexes}</Table.Td>
                <Table.Td ta="right">{t.seq_scan.toLocaleString()}</Table.Td>
                <Table.Td ta="right">{t.idx_scan.toLocaleString()}</Table.Td>
                <Table.Td ta="right">{t.dead.toLocaleString()}</Table.Td>
              </Table.Tr>
            ))}
            {tables.length === 0 && (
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
  )
}

function TableDetails({ id, name, table }: { id: number; name: string; table: string }) {
  const q = useBrowse(id, name, { table, offset: 0, limit: 1 })
  return (
    <Stack>
      <Reading q={q} />
      {q.data?.meta && <Structure meta={q.data.meta} />}
    </Stack>
  )
}

function Result({ run }: { run: ReturnType<typeof useRunQuery> }) {
  const res: QueryResult | undefined = run.data
  if (run.isPending) return <Loader size="sm" />
  if (run.isError) return <Alert color="red">{run.error.message}</Alert>
  if (!res) {
    return (
      <Text size="sm" c="dimmed">
        Write a statement and run it, or pick a table on the left to see its rows.
      </Text>
    )
  }
  if (res.error) {
    return (
      <Alert color="red" variant="light" title="The database refused it">
        <Text size="sm" ff="monospace" style={{ whiteSpace: 'pre-wrap' }}>
          {res.error}
        </Text>
      </Alert>
    )
  }
  return (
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
          <IndexTable indexes={meta.indexes} />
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


/** Indexes with how they are used. */
function IndexTable({ indexes, showTable = false }: { indexes: PgIndex[]; showTable?: boolean }) {
  return (
    <ScrollArea>
            <Table verticalSpacing={6} horizontalSpacing="md" fz="sm">
              <Table.Thead>
                <Table.Tr>
                  {showTable && <Table.Th>Table</Table.Th>}
                  <Table.Th>Index</Table.Th>
                  <Table.Th>Definition</Table.Th>
                  <Table.Th ta="right">Size</Table.Th>
                  <Table.Th ta="right">Scans</Table.Th>
                  <Table.Th ta="right">Rows read</Table.Th>
                  <Table.Th ta="right">Cache hit</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {indexes.map((i) => (
                  <Table.Tr key={`${i.schema}.${i.table}.${i.name}`}>
                    {showTable && <Table.Td>{i.schema === 'public' || !i.schema ? i.table : `${i.schema}.${i.table}`}</Table.Td>}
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
  )
}

function IndexesTab({ indexes }: { indexes: PgIndex[] }) {
  const [unused, setUnused] = useState(false)
  const never = indexes.filter((i) => i.scans === 0 && !i.unique)
  const shown = unused ? never : indexes
  const total = indexes.reduce((n, i) => n + i.bytes, 0)
  const wasted = never.reduce((n, i) => n + i.bytes, 0)
  return (
    <Stack gap="xs">
      <Group justify="space-between">
        <Text size="sm" c="dimmed">
          {indexes.length} {indexes.length === 1 ? 'index' : 'indexes'}, {size(total)}.{' '}
          {never.length > 0 ? `${never.length} never used since the statistics began (${size(wasted)}).` : 'All of them have been used.'}
        </Text>
        <Switch size="sm" label="Only never used" checked={unused} onChange={(e) => setUnused(e.currentTarget.checked)} />
      </Group>
      <Card withBorder padding={0}>
        {shown.length === 0 ? (
          <Text c="dimmed" size="sm" p="md">
            {unused ? 'No index is unused.' : 'No indexes.'}
          </Text>
        ) : (
          <IndexTable indexes={shown} showTable />
        )}
      </Card>
      <Text size="xs" c="dimmed">
        Unique and primary key indexes are never called unused: they enforce a rule even when no query reads them. Counters begin when the
        database started or its statistics were reset.
      </Text>
    </Stack>
  )
}
