import {
  ActionIcon,
  Alert,
  Anchor,
  Badge,
  Button,
  Card,
  Group,
  List,
  Loader,
  Menu,
  Modal,
  MultiSelect,
  Stack,
  Table,
  Tabs,
  Text,
  Title,
  Tooltip,
} from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import { modals } from '@mantine/modals'
import {
  IconArrowLeft,
  IconCloud,
  IconDots,
  IconDownload,
  IconFileText,
  IconPlayerPlay,
  IconPlus,
  IconRefresh,
  IconTrash,
  IconUnlink,
} from '@tabler/icons-react'
import { useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'

import type { ClusterDetail, K8sNode, Node } from '../api'
import { api } from '../api'
import {
  useCluster,
  useDeleteCluster,
  useDestroyServer,
  useReplaceServer,
  useInstallK3s,
  useSetNodeCluster,
  useUninstallK3s,
} from '../clusters'
import { NODE_CHARTS, UsagePanel } from '../components/metrics/UsagePanel'
import { AppsCard } from '../components/clusters/AppsCard'
import { StorageCard } from '../components/clusters/StorageCard'
import { CloudServersModal } from '../components/clusters/CloudServersModal'
import { CloudStatusCard } from '../components/clusters/CloudStatusCard'
import { JobLogModal } from '../components/clusters/JobLogModal'
import { K3sBadge } from '../components/clusters/K3sBadge'
import { PlatformCard } from '../components/clusters/PlatformCard'
import { NodeStatusBadge } from '../components/nodes/NodeStatusBadge'
import { useNodes } from '../nodes'

function AddNodesModal({
  cluster,
  opened,
  onClose,
}: {
  cluster: ClusterDetail
  opened: boolean
  onClose: () => void
}) {
  const { data: nodes } = useNodes()
  const setCluster = useSetNodeCluster()
  const [selected, setSelected] = useState<string[]>([])
  const free = nodes?.filter((n) => n.cluster_id === null) ?? []

  const close = () => {
    setSelected([])
    onClose()
  }
  const submit = async () => {
    for (const id of selected) {
      await setCluster.mutateAsync({ nodeId: Number(id), clusterId: cluster.id })
    }
    close()
  }

  return (
    <Modal opened={opened} onClose={close} title={`Add nodes to ${cluster.name}`}>
      <Stack>
        {free.length === 0 ? (
          <Text size="sm" c="dimmed">
            Every node is already in a cluster. Add a machine on the{' '}
            <Anchor component={Link} to="/nodes">
              Nodes
            </Anchor>{' '}
            page first.
          </Text>
        ) : (
          <MultiSelect
            label="Nodes"
            description="Only nodes that are not in a cluster are listed."
            data={free.map((n) => ({ value: String(n.id), label: `${n.name} (${n.host})` }))}
            value={selected}
            onChange={setSelected}
            searchable
            data-autofocus
          />
        )}
        <Group justify="flex-end">
          <Button variant="default" onClick={close}>
            Cancel
          </Button>
          <Button onClick={submit} disabled={selected.length === 0} loading={setCluster.isPending}>
            Add
          </Button>
        </Group>
      </Stack>
    </Modal>
  )
}

function K8sReady({ node, k8s }: { node: Node; k8s: K8sNode[] | null }) {
  if (node.k3s.status !== 'installed' || !k8s) return <Text c="dimmed">—</Text>
  const kn = k8s.find((k) => k.name === node.name)
  if (!kn) return <Badge color="orange" variant="light">missing</Badge>
  return (
    <Badge color={kn.ready ? 'green' : 'red'} variant="light">
      {kn.ready ? 'Ready' : 'NotReady'}
    </Badge>
  )
}

function NodeRow({
  node,
  cluster,
  onShowLog,
}: {
  node: Node
  cluster: ClusterDetail
  onShowLog: (n: Node, jobId: number) => void
}) {
  const install = useInstallK3s()
  const uninstall = useUninstallK3s()
  const setCluster = useSetNodeCluster()
  const destroy = useDestroyServer()
  const replace = useReplaceServer()
  const { status, role } = node.k3s
  const working = status === 'installing' || status === 'uninstalling'
  const willBeServer = cluster.server_node_id === null || cluster.server_node_id === node.id
  const serverReady = cluster.servers > 0

  const confirmInstall = () =>
    modals.openConfirmModal({
      title: `Install k3s on ${node.name}?`,
      children: (
        <Stack gap="xs">
          <Text size="sm">
            {willBeServer ? (
              <>
                <b>{node.name}</b> becomes the <b>server</b> of cluster <b>{cluster.name}</b>.
              </>
            ) : (
              <>
                <b>{node.name}</b> joins cluster <b>{cluster.name}</b> as an <b>agent</b>.
              </>
            )}
          </Text>
          <Text size="sm">minikloud checks that the node:</Text>
          <List size="sm" spacing={2}>
            <List.Item>runs Ubuntu with systemd, on x86_64 or arm64</List.Item>
            <List.Item>
              logs in as root, or as a user with passwordless <code>sudo</code>
            </List.Item>
            {!willBeServer && <List.Item>can reach the server on port 6443</List.Item>}
          </List>
          <Text size="sm">If ufw is active, minikloud opens the k3s ports.</Text>
          {node.warnings.length > 0 && (
            <Alert color="orange" title="Check this node first">
              {node.warnings.map((w) => (
                <Text size="sm" key={w}>
                  {w}
                </Text>
              ))}
            </Alert>
          )}
        </Stack>
      ),
      labels: { confirm: 'Install k3s', cancel: 'Cancel' },
      onConfirm: () =>
        install.mutate(node.id, { onSuccess: (job) => onShowLog(node, job.id) }),
    })

  const confirmUninstall = () =>
    modals.openConfirmModal({
      title: `Uninstall k3s from ${node.name}?`,
      children: (
        <Text size="sm">
          {role === 'server'
            ? 'This removes the cluster’s control plane and all its data. Workloads are lost.'
            : 'The node leaves the cluster. Pods running on it are lost.'}
        </Text>
      ),
      labels: { confirm: 'Uninstall', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () =>
        uninstall.mutate(node.id, { onSuccess: (job) => onShowLog(node, job.id) }),
    })

  const canInstall = status === 'none' || status === 'failed'
  const installBlocked = !willBeServer && !serverReady

  return (
    <Table.Tr>
      <Table.Td>
        <Text component={Link} to={`/nodes/${node.id}`} fw={500} size="sm" c="inherit">
          {node.name}
        </Text>
      </Table.Td>
      <Table.Td>
        <Text size="sm" ff="monospace">
          {node.host}
        </Text>
        {node.public_host && (
          <Text size="xs" c="dimmed" ff="monospace">
            public {node.public_host}
          </Text>
        )}
      </Table.Td>
      <Table.Td>
        <NodeStatusBadge node={node} />
      </Table.Td>
      <Table.Td>
        <K3sBadge node={node} />
      </Table.Td>
      <Table.Td>{node.k3s.version ?? '—'}</Table.Td>
      <Table.Td>
        <K8sReady node={node} k8s={cluster.k8s_nodes} />
      </Table.Td>
      <Table.Td>
        <Group gap={4} justify="flex-end" wrap="nowrap">
          {canInstall && (
            <Tooltip
              label="Install k3s on the server node first"
              disabled={!installBlocked}
              withArrow
            >
              <Button
                size="xs"
                variant="light"
                leftSection={<IconPlayerPlay size={14} />}
                onClick={confirmInstall}
                loading={install.isPending}
                disabled={installBlocked}
              >
                {status === 'failed' ? 'Retry' : willBeServer ? 'Install server' : 'Install agent'}
              </Button>
            </Tooltip>
          )}
          {node.last_job_id && (
            <Tooltip label="Show log" withArrow>
              <ActionIcon
                variant="subtle"
                color="gray"
                aria-label={`Show log for ${node.name}`}
                onClick={() => onShowLog(node, node.last_job_id!)}
              >
                <IconFileText size={16} />
              </ActionIcon>
            </Tooltip>
          )}
          <Menu position="bottom-end" withinPortal>
            <Menu.Target>
              <ActionIcon
                variant="subtle"
                color="gray"
                aria-label={`More actions for ${node.name}`}
                disabled={working}
              >
                <IconDots size={16} />
              </ActionIcon>
            </Menu.Target>
            <Menu.Dropdown>
              {(status === 'installed' || status === 'failed') && (
                <Menu.Item color="red" leftSection={<IconTrash size={16} />} onClick={confirmUninstall}>
                  Uninstall k3s
                </Menu.Item>
              )}
              {node.cloud && (
                <Menu.Item
                  color="red"
                  leftSection={<IconRefresh size={16} />}
                  onClick={() =>
                    modals.openConfirmModal({
                      title: `Replace ${node.name}?`,
                      children: (
                        <Text size="sm">
                          This deletes the server at the cloud provider, if it is still there, and makes a new one of the
                          same size that joins the cluster. Whatever was on the old server is gone. minikloud refuses
                          while the cluster has apps.
                        </Text>
                      ),
                      labels: { confirm: 'Replace server', cancel: 'Cancel' },
                      confirmProps: { color: 'red' },
                      onConfirm: () => replace.mutate(node.id, { onSuccess: (job) => onShowLog(node, job.id) }),
                    })
                  }
                >
                  Replace server
                </Menu.Item>
              )}
              {node.cloud ? (
                <Menu.Item
                  color="red"
                  leftSection={<IconTrash size={16} />}
                  onClick={() =>
                    modals.openConfirmModal({
                      title: `Destroy ${node.name}?`,
                      children: (
                        <Text size="sm">
                          This deletes the server at the cloud provider, with everything on it, and stops its bill. It
                          cannot be undone. minikloud refuses while the cluster has apps.
                        </Text>
                      ),
                      labels: { confirm: 'Destroy server', cancel: 'Cancel' },
                      confirmProps: { color: 'red' },
                      onConfirm: () => destroy.mutate(node.id),
                    })
                  }
                >
                  Destroy server
                </Menu.Item>
              ) : (
                <Menu.Item
                  leftSection={<IconUnlink size={16} />}
                  disabled={status !== 'none'}
                  onClick={() => setCluster.mutate({ nodeId: node.id, clusterId: null })}
                >
                  Remove from cluster
                </Menu.Item>
              )}
            </Menu.Dropdown>
          </Menu>
        </Group>
      </Table.Td>
    </Table.Tr>
  )
}

export function ClusterDetailPage() {
  const id = Number(useParams().id)
  const { data: cluster, isPending, isError, error } = useCluster(id)
  const del = useDeleteCluster()
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const [addOpened, add] = useDisclosure()
  const [cloudOpened, cloudModal] = useDisclosure()
  const [log, setLog] = useState<{ jobId: number; nodeName: string } | null>(null)

  if (isPending) return <Loader />
  if (isError) return <Alert color="red">{error.message}</Alert>

  const confirmDelete = () =>
    modals.openConfirmModal({
      title: `Delete cluster ${cluster.name}?`,
      children: (
        <Text size="sm">
          {cluster.kind === 'kubeconfig'
            ? 'minikloud forgets the kubeconfig. The cluster itself is not touched.'
            : 'Its nodes stay in minikloud and are no longer in any cluster.'}
        </Text>
      ),
      labels: { confirm: 'Delete', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => del.mutate(cluster.id, { onSuccess: () => navigate('/clusters') }),
    })

  const hasK3s = cluster.nodes.some((n) => n.k3s.status !== 'none')
  const firstTab = cluster.capabilities.nodes ? 'nodes' : 'apps'
  const tab = params.get('tab') ?? firstTab

  return (
    <Stack>
      <Anchor component={Link} to="/clusters" size="sm">
        <Group gap={4}>
          <IconArrowLeft size={14} /> Clusters
        </Group>
      </Anchor>
      <Group justify="space-between">
        <div>
          <Title order={2}>{cluster.name}</Title>
          <Text c="dimmed">
            {cluster.kind === 'kubeconfig'
              ? 'An existing cluster, connected with a kubeconfig'
              : `${cluster.servers} server · ${cluster.agents} ${cluster.agents === 1 ? 'agent' : 'agents'}`}
            {cluster.tailscale && ' · on the tailnet'}
          </Text>
        </div>
        <Group>
          {cluster.kind === 'k3s' && (
            <Button
              component="a"
              href={api.kubeconfigUrl(cluster.id)}
              variant="default"
              leftSection={<IconDownload size={16} />}
              disabled={!cluster.has_kubeconfig}
            >
              kubeconfig
            </Button>
          )}
          <Tooltip label="Uninstall k3s from every node first" disabled={!hasK3s} withArrow>
            <Button
              color="red"
              variant="light"
              leftSection={<IconTrash size={16} />}
              onClick={confirmDelete}
              disabled={hasK3s}
            >
              Delete
            </Button>
          </Tooltip>
        </Group>
      </Group>

      {cluster.k8s_error && (
        <Alert color="orange" title="Cannot read cluster state from the server">
          {cluster.k8s_error}
        </Alert>
      )}

      <Tabs value={tab} onChange={(v) => setParams(v && v !== firstTab ? { tab: v } : {}, { replace: true })} keepMounted={false}>
        <Tabs.List>
          {cluster.capabilities.nodes && <Tabs.Tab value="nodes">Nodes</Tabs.Tab>}
          <Tabs.Tab value="apps">Apps</Tabs.Tab>
          <Tabs.Tab value="storage">Storage</Tabs.Tab>
          <Tabs.Tab value="usage">Usage</Tabs.Tab>
          <Tabs.Tab value="platform">Platform</Tabs.Tab>
        </Tabs.List>
        {cluster.capabilities.nodes && (
          <Tabs.Panel value="nodes" pt="md">
            <Stack>
              {cluster.capabilities.nodes && (
                <CloudStatusCard clusterId={cluster.id} onShowLog={(job) => setLog({ jobId: job.id, nodeName: cluster.name })} />
              )}

              {cluster.capabilities.nodes && (
              <Card withBorder padding={0}>
                <Group justify="space-between" p="md">
                  <Text fw={600}>Nodes</Text>
                  <Group gap="xs">
                    <Button size="xs" variant="default" leftSection={<IconCloud size={14} />} onClick={cloudModal.open}>
                      Create cloud servers
                    </Button>
                    <Button size="xs" leftSection={<IconPlus size={14} />} onClick={add.open}>
                      Add nodes
                    </Button>
                  </Group>
                </Group>
                {cluster.nodes.length === 0 ? (
                  <Text c="dimmed" size="sm" px="md" pb="md">
                    No nodes in this cluster yet.
                  </Text>
                ) : (
                  <Table.ScrollContainer minWidth={820}>
                    <Table verticalSpacing="sm" horizontalSpacing="md" style={{ whiteSpace: 'nowrap' }}>
                      <Table.Thead>
                        <Table.Tr>
                          <Table.Th>Name</Table.Th>
                          <Table.Th>Host</Table.Th>
                          <Table.Th>SSH</Table.Th>
                          <Table.Th>k3s</Table.Th>
                          <Table.Th>Version</Table.Th>
                          <Table.Th>Kubernetes</Table.Th>
                          <Table.Th />
                        </Table.Tr>
                      </Table.Thead>
                      <Table.Tbody>
                        {cluster.nodes.map((n) => (
                          <NodeRow
                            key={n.id}
                            node={n}
                            cluster={cluster}
                            onShowLog={(node, jobId) => setLog({ jobId, nodeName: node.name })}
                          />
                        ))}
                      </Table.Tbody>
                    </Table>
                  </Table.ScrollContainer>
                )}
              </Card>
              )}
            </Stack>
          </Tabs.Panel>
        )}
        <Tabs.Panel value="apps" pt="md">
              <AppsCard clusterId={cluster.id} />
        </Tabs.Panel>
        <Tabs.Panel value="storage" pt="md">
              <StorageCard clusterId={cluster.id} />
        </Tabs.Panel>
        <Tabs.Panel value="usage" pt="md">
          <UsagePanel subject={`cluster:${cluster.id}`} charts={NODE_CHARTS} />
        </Tabs.Panel>
        <Tabs.Panel value="platform" pt="md">
              <PlatformCard
                clusterId={cluster.id}
                clusterName={cluster.name}
                onShowLog={(jobId) => setLog({ jobId, nodeName: cluster.name })}
              />
        </Tabs.Panel>
      </Tabs>

      <AddNodesModal cluster={cluster} opened={addOpened} onClose={add.close} />
      <CloudServersModal
        clusterId={cluster.id}
        clusterName={cluster.name}
        hasServer={cluster.servers > 0 || cluster.node_count > 0}
        tailscale={cluster.tailscale}
        opened={cloudOpened}
        onClose={cloudModal.close}
        onStarted={(job) => setLog({ jobId: job.id, nodeName: cluster.name })}
      />
      <JobLogModal jobId={log?.jobId ?? null} nodeName={log?.nodeName} onClose={() => setLog(null)} />
    </Stack>
  )
}
