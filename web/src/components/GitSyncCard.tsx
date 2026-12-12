import { Alert, Badge, Button, Card, Code, CopyButton, Group, PasswordInput, SegmentedControl, Stack, Switch, Text, TextInput, Title } from '@mantine/core'
import { modals } from '@mantine/modals'
import { IconCheck, IconCopy, IconRefresh } from '@tabler/icons-react'
import { Link } from 'react-router'
import { useEffect, useState } from 'react'

import type { GitSync, GitSyncItem, GitSyncMode, GitSyncReport } from '../api'
import { useClusters, usePlatform } from '../clusters'
import { formatRelative } from '../format'
import {
  useGitSync,
  useGitSyncApply,
  useGitSyncExport,
  useGitSyncPlan,
  useRotateGitSyncHook,
  useSetGitSync,
} from '../gitsync'

const actionColor: Record<GitSyncItem['action'], string> = {
  create: 'green',
  update: 'blue',
  deploy: 'blue',
  delete: 'red',
  unchanged: 'gray',
  orphan: 'yellow',
  invalid: 'red',
}

const actionText: Record<GitSyncItem['action'], string> = {
  create: 'create',
  update: 'update',
  deploy: 'deploy',
  delete: 'delete',
  unchanged: 'no change',
  orphan: 'not in repo',
  invalid: 'invalid',
}

/** One cluster with Forgejo installed: a button that starts the address of a repository in it. */
function ForgejoOption({ id, name, onPick }: { id: number; name: string; onPick: (prefix: string) => void }) {
  const platform = usePlatform(id)
  const on = platform.data?.components.some((c) => c.name === 'forgejo' && c.installed !== '')
  if (!on) return null
  return (
    <Group gap="xs">
      <Button size="compact-xs" variant="light" onClick={() => onPick(`forgejo://${id}/`)}>
        Use the Forgejo of {name}
      </Button>
      <Text size="xs" c="dimmed">
        Make the repository and an access token in{' '}
        <a href={`/portal/${id}/forgejo/`} target="_blank" rel="noopener">
          Forgejo
        </a>{' '}
        (Settings, Applications), then enter the token below.
      </Text>
    </Group>
  )
}

function ForgejoPicks({ onPick }: { onPick: (prefix: string) => void }) {
  const clusters = useClusters().data ?? []
  return (
    <>
      {clusters.map((c) => (
        <ForgejoOption key={c.id} id={c.id} name={c.name} onPick={onPick} />
      ))}
    </>
  )
}

function ItemList({ report, showUnchanged }: { report: GitSyncReport; showUnchanged: boolean }) {
  const items = report.items.filter((i) => showUnchanged || i.action !== 'unchanged')
  const hidden = report.items.length - items.length
  return (
    <Stack gap="xs">
      {items.length === 0 && <Text size="sm" c="dimmed">Nothing to change.</Text>}
      {items.map((i) => (
        <div key={`${i.kind}/${i.cluster}/${i.name ?? ''}/${i.path ?? ''}`}>
          <Group gap="xs" wrap="nowrap">
            <Badge color={actionColor[i.action]} variant="light" w={92}>
              {actionText[i.action]}
            </Badge>
            <Text size="sm" ff="monospace" style={{ wordBreak: 'break-all' }}>
              {i.path ?? `${i.cluster}/${i.name}`}
            </Text>
            {i.applied && <IconCheck size={14} color="var(--mantine-color-green-6)" />}
          </Group>
          {(i.error || i.note) && (
            <Text size="xs" c={i.error ? 'red' : 'dimmed'} ml={100}>
              {i.error ?? i.note}
            </Text>
          )}
          {i.diff && (
            <Code block ml={100} mt={4} fz="xs" style={{ whiteSpace: 'pre', overflowX: 'auto' }}>
              {i.diff}
            </Code>
          )}
        </div>
      ))}
      {hidden > 0 && (
        <Text size="xs" c="dimmed">
          {hidden} unchanged {hidden === 1 ? 'file' : 'files'} not shown.
        </Text>
      )}
      {report.skipped?.map((s) => (
        <Text key={s} size="xs" c="dimmed">
          Not in the repository: {s}
        </Text>
      ))}
    </Stack>
  )
}

const modeHelp: Record<GitSyncMode, string> = {
  off: 'minikloud does not touch the repository.',
  export:
    'minikloud writes its configuration to the repository, one commit per change. It is a backup and a history. Edits made in the repository are overwritten.',
  sync: 'The repository is the source. What is committed to it is applied, after the whole tree has been checked. A change made in minikloud to an app or a cluster it declares is committed to it first, and refused if the repository moved or holds changes that are not applied yet.',
}

export function GitSyncCard() {
  const { data, isPending, isError, error } = useGitSync()
  if (isPending) return null
  if (isError) return <Alert color="red">{error.message}</Alert>
  return <Form data={data} />
}

function Form({ data }: { data: GitSync }) {
  const save = useSetGitSync()
  const exportNow = useGitSyncExport()
  const plan = useGitSyncPlan()
  const apply = useGitSyncApply()
  const rotate = useRotateGitSyncHook()

  const [repo, setRepo] = useState(data.repo)
  const [branch, setBranch] = useState(data.branch)
  const [mode, setMode] = useState<GitSyncMode>(data.mode)
  const [prune, setPrune] = useState(data.prune)
  const [token, setToken] = useState('')
  useEffect(() => {
    setRepo(data.repo)
    setBranch(data.branch)
    setMode(data.mode)
    setPrune(data.prune)
  }, [data.repo, data.branch, data.mode, data.prune])

  const dirty = repo !== data.repo || branch !== data.branch || mode !== data.mode || prune !== data.prune || token !== ''
  const hookURL = `${window.location.origin}${data.hook_path}`
  const running = exportNow.isPending || apply.isPending

  const doSave = () =>
    save.mutate({ repo, branch, mode, prune: prune && mode === 'sync', token: token === '' ? undefined : token }, { onSuccess: () => setToken('') })

  const confirmSave = () => {
    if (mode === 'sync' && data.mode !== 'sync') {
      modals.openConfirmModal({
        title: 'Make the repository the source?',
        children: (
          <Text size="sm">
            minikloud will apply what the repository holds, and refuse changes made in minikloud to the apps it
            declares. Check what would change first with <b>Preview</b>. Apps that are not in the repository are left
            as they are.
          </Text>
        ),
        labels: { confirm: 'Turn on sync', cancel: 'Cancel' },
        onConfirm: doSave,
      })
      return
    }
    if (mode === 'export' && data.mode !== 'export') {
      modals.openConfirmModal({
        title: 'Let minikloud write the repository?',
        children: (
          <Text size="sm">
            minikloud will commit its configuration to the branch and replace what it finds under{' '}
            <code>clusters/</code>. Use an empty repository, or one made for this.
          </Text>
        ),
        labels: { confirm: 'Turn on export', cancel: 'Cancel' },
        onConfirm: doSave,
      })
      return
    }
    doSave()
  }

  const report = data.report
  return (
    <Card withBorder padding="lg">
      <Stack>
        <div>
          <Title order={4}>Git sync</Title>
          <Text size="sm" c="dimmed">
            Keep apps and cluster settings in a Git repository: as a backup of what minikloud holds, or as the place
            they are changed. Secret values are never written; use <code>secret://</code> references.
          </Text>
        </div>

        <SegmentedControl
          value={mode}
          onChange={(v) => setMode(v as GitSyncMode)}
          data={[
            { value: 'off', label: 'Off' },
            { value: 'export', label: 'Export (backup)' },
            { value: 'sync', label: 'Sync (repo is the source)' },
          ]}
        />
        <Text size="sm" c="dimmed">
          {modeHelp[mode]}
        </Text>

        {mode !== 'off' && (
          <Stack gap="xs">
            <TextInput
              label="Repository"
              placeholder="https://github.com/acme/minikloud-config.git"
              description={
                <>
                  An http(s) address, or a repository in a cluster’s Forgejo: <code>forgejo://&lt;cluster id&gt;/owner/name</code>.
                </>
              }
              value={repo}
              onChange={(e) => setRepo(e.currentTarget.value)}
            />
            <ForgejoPicks onPick={(prefix) => setRepo(repo.startsWith('forgejo://') ? repo : `${prefix}owner/minikloud-config`)} />
            <Group grow align="flex-start">
              <TextInput label="Branch" value={branch} onChange={(e) => setBranch(e.currentTarget.value)} />
              <PasswordInput
                label="Access token"
                description={
                  data.has_token
                    ? 'One is saved. Leave empty to keep it. A token that can write to the repository is needed to export.'
                    : 'Needed for a private repository, and to export.'
                }
                value={token}
                onChange={(e) => setToken(e.currentTarget.value)}
                autoComplete="off"
              />
            </Group>
          </Stack>
        )}

        {mode === 'sync' && (
          <Switch
            label="Delete apps that are removed from the repository"
            description="Off: an app whose file is removed is left running and shown as not in repo. On: minikloud deletes it, but only an app that sync managed, never one with a database, and not when most apps are removed at once."
            checked={prune}
            onChange={(e) => setPrune(e.currentTarget.checked)}
          />
        )}

        <Group>
          <Button onClick={confirmSave} disabled={!dirty} loading={save.isPending}>
            Save
          </Button>
          {data.mode === 'export' && !dirty && (
            <Button variant="default" loading={exportNow.isPending} onClick={() => exportNow.mutate()}>
              Export now
            </Button>
          )}
          {data.mode !== 'off' && !dirty && (
            <Button variant="default" loading={plan.isPending} disabled={running} onClick={() => plan.mutate()}>
              Preview what the repository would change
            </Button>
          )}
          {data.mode === 'sync' && !dirty && (
            <Button variant="default" loading={apply.isPending} disabled={plan.isPending} onClick={() => apply.mutate()}>
              Apply now
            </Button>
          )}
        </Group>

        {data.awaiting_approval.length > 0 && (
          <Alert color="yellow" variant="light" title="Waiting for your approval">
            <Stack gap={4}>
              <Text size="sm">
                Sync does not destroy or replace a cloud resource that holds data. Open the app and deploy it allowing
                resource changes if you mean it.
              </Text>
              {data.awaiting_approval.map((a) => (
                <Text key={`${a.app}/${a.resource}`} size="sm">
                  <Text component={Link} to="/apps" span c="blue" inherit>
                    {a.app}
                  </Text>
                  {' · '}
                  {a.resource}: {a.message}
                </Text>
              ))}
            </Stack>
          </Alert>
        )}

        {data.last_error && <Alert color="red" variant="light" title="The last run failed">{data.last_error}</Alert>}
        {data.last_run && !data.last_error && data.mode !== 'off' && (
          <Text size="sm" c="dimmed">
            Last run {formatRelative(data.last_run)}
            {data.last_commit && (
              <>
                {' '}at commit <Code>{data.last_commit.slice(0, 7)}</Code>
              </>
            )}
            .
          </Text>
        )}

        {plan.data && (
          <Stack gap="xs">
            <Text fw={600} size="sm">Preview of {plan.data.commit?.slice(0, 7) ?? 'the repository'}</Text>
            <ItemList report={plan.data} showUnchanged={false} />
          </Stack>
        )}
        {!plan.data && report && data.mode === 'sync' && report.items.some((i) => i.action !== 'unchanged') && (
          <Stack gap="xs">
            <Text fw={600} size="sm">What the last run did</Text>
            {report.error && <Alert color="red" variant="light">{report.error}</Alert>}
            <ItemList report={report} showUnchanged={false} />
          </Stack>
        )}

        {data.mode === 'sync' && (
          <Stack gap={4}>
            <Text fw={600} size="sm">Apply on push</Text>
            <Text size="sm" c="dimmed">
              Add this URL as a webhook in the repository (push events, JSON), so a merge is applied at once. Without
              it, minikloud looks every two minutes.
            </Text>
            <Group wrap="nowrap">
              <Code style={{ wordBreak: 'break-all' }}>{hookURL}</Code>
              <CopyButton value={hookURL}>
                {({ copied, copy }) => (
                  <Button size="xs" variant="default" onClick={copy} leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}>
                    {copied ? 'Copied' : 'Copy'}
                  </Button>
                )}
              </CopyButton>
              <Button size="xs" variant="subtle" color="gray" leftSection={<IconRefresh size={14} />} loading={rotate.isPending} onClick={() => rotate.mutate()}>
                New URL
              </Button>
            </Group>
          </Stack>
        )}
      </Stack>
    </Card>
  )
}
