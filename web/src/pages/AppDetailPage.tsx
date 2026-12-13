import { Alert, Badge, Button, Card, Checkbox, Group, Loader, SegmentedControl, Stack, Tabs, Text, Textarea, Title } from '@mantine/core'
import { IconArrowLeft, IconArrowUpRight, IconFileText, IconRocket, IconStack2, IconTrash } from '@tabler/icons-react'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'

import { appName, statusColor } from '../appgroups'
import { useApp, useApps, useAppStatus, useDeleteApp, useDeployApp, useResources, useUpdateAppSpec } from '../apps'
import { AppStatusBadge } from '../components/apps/AppStatusBadge'
import { confirmApp } from '../components/apps/confirm'
import { AddToEnvironmentModal, PromoteModal } from '../components/apps/EnvironmentModals'
import { AttachmentsCard } from '../components/apps/AttachmentsCard'
import { APP_CHARTS, UsagePanel } from '../components/metrics/UsagePanel'
import { AppLinks } from '../components/apps/AppLinks'
import { ClusterCard } from '../components/apps/ClusterCard'
import { BackupsCard } from '../components/apps/BackupsCard'
import { ScaleCard } from '../components/apps/ScaleCard'
import { PodsCard } from '../components/apps/PodsCard'
import { ResourcesCard } from '../components/apps/ResourcesCard'
import { PushDeployCard, ReleasesCard } from '../components/apps/ReleasesCard'
import { WorkloadTable } from '../components/apps/WorkloadTable'
import { JobLogModal } from '../components/clusters/JobLogModal'
import { formatRelative } from '../format'

export function AppDetailPage() {
  const id = Number(useParams().id)
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const allApps = useApps().data
  const tab = params.get('tab') ?? 'overview'
  const qc = useQueryClient()
  const { data: app, isPending, isError, error } = useApp(id)
  const live = app !== undefined && app.status !== 'draft'
  const status = useAppStatus(id, live)
  const update = useUpdateAppSpec(id)
  const deploy = useDeployApp(id)
  const remove = useDeleteApp()
  const resources = useResources(id)

  // The user's edit, or null to show the server's copy.
  const [draft, setDraft] = useState<string | null>(null)
  const [jobId, setJobId] = useState<number | null>(null)
  const [adding, setAdding] = useState(false)
  const [promoting, setPromoting] = useState(false)
  const [all, setAll] = useState(false)

  if (isPending) return <Loader />
  if (isError) return <Alert color="red">{error.message}</Alert>

  const spec = draft ?? app.spec ?? ''
  const dirty = draft !== null && draft !== app.spec
  const deploying = app.status === 'deploying'
  const lastJob = app.last_job_id ?? null
  const siblings = app.base ? (allApps ?? []).filter((x) => x.base === app.base) : []

  const confirmDeploy = () =>
    confirmApp(app, {
      title: `Deploy ${app.name} to ${app.cluster_name}?`,
      children: (
        <Text size="sm">
          minikloud applies the spec in the namespace app-{app.name}: data services first, then the release
          command, then the processes in dependency order. Processes that are no longer in the spec are removed.
        </Text>
      ),
      label: 'Deploy',
      onConfirm: (confirm) => deploy.mutate({ confirm }, { onSuccess: (job) => setJobId(job.id) }),
    })

  // Resources hold data, so deleting the app keeps them unless asked.
  const owned = resources.data ?? []
  const destroyToo = { current: false }
  const confirmDelete = () =>
    confirmApp(app, {
      title: `Delete ${app.name}?`,
      children: (
        <Stack gap="sm">
          {app.managed_by && (
            <Text size="sm">
              Its file, <code>{app.managed_by}</code>, is removed from the repository first.
            </Text>
          )}
          <Text size="sm">
            {app.status === 'draft'
              ? 'The app was never deployed, so only the spec is deleted.'
              : `This deletes the namespace app-${app.name} on ${app.cluster_name}: the processes, and the data services with their volumes. The data cannot be recovered.`}
          </Text>
          {owned.length > 0 && (
            <Checkbox
              color="red"
              label={`Also destroy its ${owned.length} cloud resource${owned.length === 1 ? '' : 's'} (${owned.map((r) => r.name).join(', ')}) and their data`}
              description="Left unchecked, they are kept, and can be destroyed later from Storage."
              onChange={(e) => (destroyToo.current = e.currentTarget.checked)}
            />
          )}
        </Stack>
      ),
      label: 'Delete',
      color: 'red',
      onConfirm: (confirm) =>
        remove.mutate(
          { id: app.id, confirm, destroyResources: destroyToo.current ? app.name : undefined },
          { onSuccess: () => navigate('/apps') },
        ),
    })

  return (
    <Stack>
      <Group>
        <Button component={Link} to="/apps" variant="subtle" color="gray" leftSection={<IconArrowLeft size={16} />}>
          Apps
        </Button>
      </Group>

      <Group justify="space-between" align="flex-start">
        <div>
          <Group gap="sm">
            <Title order={2}>{appName(app)}</Title>
            <AppStatusBadge status={app.status} />
            {app.environment && (
              <Badge variant="light" size="lg" color={app.protected ? 'orange' : undefined}>
                {app.environment}{app.protected ? ' · protected' : ''}
              </Badge>
            )}
          </Group>
          <Text c="dimmed">
            {app.environment && app.name !== appName(app) && (
              <>
                <code>{app.name}</code> ·{' '}
              </>
            )}
            {app.deployed_at ? `Deployed ${formatRelative(app.deployed_at)}` : 'Not deployed yet'}
          </Text>
        </div>
        <Group gap="xs">
          {lastJob !== null && (
            <Button variant="default" leftSection={<IconFileText size={16} />} onClick={() => setJobId(lastJob)}>
              Last log
            </Button>
          )}
          <Button
            leftSection={<IconRocket size={16} />}
            onClick={confirmDeploy}
            loading={deploy.isPending}
            disabled={deploying || dirty || !!app.problem}
          >
            {app.status === 'draft' ? 'Deploy' : 'Redeploy'}
          </Button>
          {app.base && (
            <Button
              variant="default"
              leftSection={<IconArrowUpRight size={16} />}
              onClick={() => setPromoting(true)}
              disabled={deploying}
            >
              Promote
            </Button>
          )}
          <Button variant="default" leftSection={<IconStack2 size={16} />} onClick={() => setAdding(true)}>
            {app.base ? 'Add environment' : 'Add to environment'}
          </Button>
          <Button
            color="red"
            variant="light"
            leftSection={<IconTrash size={16} />}
            onClick={confirmDelete}
            loading={remove.isPending}
            disabled={deploying}
          >
            Delete
          </Button>
        </Group>
      </Group>

      {siblings.length > 1 && (
        <Group>
          <SegmentedControl
            value={String(app.id)}
            onChange={(v) => navigate({ pathname: `/apps/${v}`, search: params.toString() })}
            data={siblings.map((a) => ({
              value: String(a.id),
              label: (
                <Group gap={6} wrap="nowrap" justify="center">
                  <span style={{ width: 8, height: 8, borderRadius: 4, background: `var(--mantine-color-${statusColor[a.status]}-6)` }} />
                  {a.environment}
                  {a.protected ? ' 🔒' : ''}
                </Group>
              ),
            }))}
          />
          <Text size="sm" c="dimmed">
            {siblings.length} environments of {appName(app)}
          </Text>
        </Group>
      )}

      <ClusterCard app={app} />

      {app.managed_by && (
        <Alert color="blue" variant="light" title="Managed by Git sync">
          This app is declared in <code>{app.managed_by}</code>. Saving the spec here commits it to the repository
          first, and deleting the app removes the file. A change made in the repository is applied by minikloud. If the
          repository changed after you opened this page, saving is refused: reload and edit again.
        </Alert>
      )}

      {app.urls && app.urls.length > 0 && <AppLinks urls={app.urls} />}
      {app.status === 'failed' && (
        <Alert color="red" title="The last deploy failed">
          Open the log to see why. Fix the cause and deploy again; deploying is safe to repeat.
        </Alert>
      )}
      {app.problem && (
        <Alert color="orange" title="Not ready to deploy">
          {app.problem}
        </Alert>
      )}

      <Tabs
        value={tab}
        onChange={(v) => setParams(v && v !== 'overview' ? { tab: v } : {}, { replace: true })}
        keepMounted={false}
      >
        <Tabs.List>
          <Tabs.Tab value="overview">Overview</Tabs.Tab>
          <Tabs.Tab value="releases">Releases</Tabs.Tab>
          <Tabs.Tab value="metrics">Metrics</Tabs.Tab>
          <Tabs.Tab value="storage">Storage</Tabs.Tab>
          <Tabs.Tab value="spec">Spec</Tabs.Tab>
        </Tabs.List>
        <Tabs.Panel value="overview" pt="md">
          <Stack>
            {live && (
              <Card withBorder padding={0}>
                <Group p="md" justify="space-between">
                  <Text fw={600}>Processes</Text>
                  {status.isFetching && <Loader size="xs" />}
                </Group>
                {status.data?.error && (
                  <Alert color="orange" mx="md" mb="md">
                    Could not read the cluster: {status.data.error}
                  </Alert>
                )}
                {status.data && status.data.workloads.length > 0 && <WorkloadTable workloads={status.data.workloads} />}
                {status.data && !status.data.error && status.data.workloads.length === 0 && (
                  <Text size="sm" c="dimmed" px="md" pb="md">
                    Nothing is running for this app on the cluster.
                  </Text>
                )}
              </Card>
            )}

            <ScaleCard app={app} onDeploying={setJobId} />

            {live && <PodsCard appId={id} />}
          </Stack>
        </Tabs.Panel>
        <Tabs.Panel value="releases" pt="md">
          <Stack>
            <ReleasesCard app={app} onShowLog={setJobId} onStarted={setJobId} />

            <PushDeployCard app={app} />
          </Stack>
        </Tabs.Panel>
        <Tabs.Panel value="metrics" pt="md">
          <UsagePanel subject={`app:${app.id}`} charts={APP_CHARTS} />
        </Tabs.Panel>
        <Tabs.Panel value="storage" pt="md">
          <Stack>
            <AttachmentsCard app={app} />

            <ResourcesCard app={app} onShowLog={setJobId} />

            <BackupsCard app={app} onShowLog={setJobId} />
          </Stack>
        </Tabs.Panel>
        <Tabs.Panel value="spec" pt="md">
          <Stack>
            <Card withBorder padding="lg">
              <Stack>
                <div>
                  <Text fw={600}>Spec</Text>
                  <Text size="sm" c="dimmed">
                    Secret values and database passwords are kept by minikloud and are not shown. Leave a value empty to
                    keep it, or type a new one to replace it. Add <code>domains: [app.example.com]</code> to a web service to serve
                    it over HTTP on port 80 of the cluster's nodes; DNS must point at them. Replace a service's
                    <code>image</code> with <code>build: {'{'}repo: https://github.com/org/repo, ref: main{'}'}</code> to
                    build it from the repository's Dockerfile on each deploy. Changes apply on the next deploy.
                  </Text>
                </div>
                <Textarea
                  aria-label="App spec"
                  autosize
                  minRows={10}
                  maxRows={36}
                  styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)', fontSize: 13 } }}
                  value={spec}
                  onChange={(e) => setDraft(e.currentTarget.value)}
                  disabled={deploying}
                />
                {app.environment && (
                  <Text size="xs" c="dimmed">
                    This app runs in <b>{app.environment}</b>. Add an <code>envs: {'{'}{app.environment}: ...{'}'}</code> block to
                    change replicas, size, image, domains or variables for one environment only; everything else is shared.
                  </Text>
                )}
                <Group justify="flex-end">
                  {app.base && (
                    <Checkbox
                      label="Apply to every environment"
                      checked={all}
                      onChange={(e) => setAll(e.currentTarget.checked)}
                    />
                  )}
                  <Button variant="default" disabled={!dirty} onClick={() => setDraft(null)}>
                    Discard
                  </Button>
                  <Button disabled={!dirty || deploying} loading={update.isPending} onClick={() => update.mutate({ spec, all, base: app.git_commit }, { onSuccess: () => setDraft(null) })}>
                    Save spec
                  </Button>
                </Group>
              </Stack>
            </Card>
          </Stack>
        </Tabs.Panel>
      </Tabs>

      <AddToEnvironmentModal
        app={app}
        opened={adding}
        onClose={() => setAdding(false)}
        onAdded={(a) => {
          setAdding(false)
          navigate(`/apps/${a.id}`)
        }}
      />

      <PromoteModal
        app={app}
        opened={promoting}
        onClose={() => setPromoting(false)}
        onStarted={(job) => {
          setPromoting(false)
          setJobId(job.id)
        }}
      />

      <JobLogModal
        jobId={jobId}
        nodeName={app.name}
        onClose={() => {
          setJobId(null)
          // A backup or restore may have finished while the log was open.
          qc.invalidateQueries({ queryKey: ['apps', id] })
        }}
      />
    </Stack>
  )
}
