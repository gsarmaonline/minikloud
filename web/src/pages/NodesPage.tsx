import {
  ActionIcon,
  Alert,
  Anchor,
  Button,
  Card,
  Group,
  Loader,
  Menu,
  Stack,
  Table,
  Text,
  Title,
  Tooltip,
} from '@mantine/core'
import { modals } from '@mantine/modals'
import { useDisclosure } from '@mantine/hooks'
import {
  IconAlertTriangle,
  IconDots,
  IconKey,
  IconPlus,
  IconRefresh,
  IconShieldX,
  IconTrash,
} from '@tabler/icons-react'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'

import type { Node } from '../api'
import { K3sBadge } from '../components/clusters/K3sBadge'
import { AddNodeModal } from '../components/nodes/AddNodeModal'
import { EditAccessModal } from '../components/nodes/EditAccessModal'
import { ImportedNodes } from '../components/imports/ImportedNodes'
import { ImportedSection } from '../components/imports/ImportedSection'
import { NodeStatusBadge } from '../components/nodes/NodeStatusBadge'
import { SSHKeyInstructions } from '../components/nodes/SSHKeyInstructions'
import { useClusters } from '../clusters'
import { formatMemory } from '../format'
import { useCheckNode, useDeleteNode, useNodes, useResetNodeHostKey } from '../nodes'

const authLabels = {
  minikloud_key: 'minikloud key',
  password: 'password',
  private_key: 'private key',
} as const

function NodeActions({ node, onEditAccess }: { node: Node; onEditAccess: (n: Node) => void }) {
  const check = useCheckNode()
  const reset = useResetNodeHostKey()
  const del = useDeleteNode()
  const hostKeyChanged = node.last_error?.includes('host key changed') ?? false

  const confirmReset = () =>
    modals.openConfirmModal({
      title: `Trust new host key for ${node.name}?`,
      children: (
        <Text size="sm">
          Do this only if you rebuilt or reinstalled the machine. A changed host key can also mean
          that someone is intercepting the connection.
        </Text>
      ),
      labels: { confirm: 'Trust new key', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => reset.mutate(node.id),
    })

  const confirmDelete = () =>
    modals.openConfirmModal({
      title: `Remove ${node.name}?`,
      children: (
        <Text size="sm">
          minikloud stops managing this machine. Nothing on the machine is changed, and its
          authorized_keys still contains the minikloud key.
        </Text>
      ),
      labels: { confirm: 'Remove', cancel: 'Cancel' },
      confirmProps: { color: 'red' },
      onConfirm: () => del.mutate(node.id),
    })

  return (
    <Group gap={4} justify="flex-end" wrap="nowrap" onClick={(e) => e.stopPropagation()}>
      <ActionIcon
        variant="subtle"
        color="gray"
        aria-label={`Check ${node.name}`}
        loading={check.isPending}
        onClick={() => check.mutate(node.id)}
      >
        <IconRefresh size={16} />
      </ActionIcon>
      <Menu position="bottom-end" withinPortal>
        <Menu.Target>
          <ActionIcon variant="subtle" color="gray" aria-label={`More actions for ${node.name}`}>
            <IconDots size={16} />
          </ActionIcon>
        </Menu.Target>
        <Menu.Dropdown>
          <Menu.Item leftSection={<IconKey size={16} />} onClick={() => onEditAccess(node)}>
            Change SSH login
          </Menu.Item>
          {hostKeyChanged && (
            <Menu.Item leftSection={<IconShieldX size={16} />} onClick={confirmReset}>
              Trust new host key
            </Menu.Item>
          )}
          <Menu.Divider />
          <Menu.Item
            color="red"
            leftSection={<IconTrash size={16} />}
            onClick={confirmDelete}
            disabled={node.k3s.status !== 'none'}
          >
            Remove node
          </Menu.Item>
        </Menu.Dropdown>
      </Menu>
    </Group>
  )
}

function EmptyState({ onAdd }: { onAdd: () => void }) {
  return (
    <Card withBorder padding="xl">
      <Stack>
        <div>
          <Title order={4}>No nodes yet</Title>
          <Text c="dimmed" size="sm">
            A node is any machine minikloud can reach over SSH: a VM, a cloud instance, or a server
            in a rack.
          </Text>
        </div>
        <SSHKeyInstructions />
        <Group>
          <Button leftSection={<IconPlus size={16} />} onClick={onAdd}>
            Add node
          </Button>
        </Group>
      </Stack>
    </Card>
  )
}

export function NodesPage() {
  const { data: nodes, isPending, isError, error } = useNodes()
  const { data: clusters } = useClusters()
  const clusterName = (id: number | null) => clusters?.find((c) => c.id === id)?.name
  const navigate = useNavigate()
  const [addOpened, add] = useDisclosure()
  const [editing, setEditing] = useState<Node | null>(null)

  return (
    <Stack>
      <Group justify="space-between">
        <div>
          <Title order={2}>Nodes</Title>
          <Text c="dimmed">Machines that minikloud manages over SSH.</Text>
        </div>
        {nodes && nodes.length > 0 && (
          <Button leftSection={<IconPlus size={16} />} onClick={add.open}>
            Add node
          </Button>
        )}
      </Group>

      {isPending && <Loader />}
      {isError && <Alert color="red">{error.message}</Alert>}
      {nodes && nodes.length === 0 && <EmptyState onAdd={add.open} />}
      {nodes && nodes.length > 0 && (
        <Card withBorder padding={0}>
          <Table.ScrollContainer minWidth={920}>
            <Table
              highlightOnHover
              verticalSpacing="sm"
              horizontalSpacing="md"
              style={{ whiteSpace: 'nowrap' }}
            >
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Name</Table.Th>
                  <Table.Th>Address</Table.Th>
                  <Table.Th>Status</Table.Th>
                  <Table.Th>Cluster</Table.Th>
                  <Table.Th>k3s</Table.Th>
                  <Table.Th>OS</Table.Th>
                  <Table.Th>CPU / Memory</Table.Th>
                  <Table.Th />
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {nodes.map((n) => (
                  <Table.Tr key={n.id} onClick={() => navigate(`/nodes/${n.id}`)} style={{ cursor: 'pointer' }}>
                    <Table.Td fw={500}>
                      <Group gap={6} wrap="nowrap">
                        {n.name}
                        {n.warnings.length > 0 && (
                          <Tooltip label={n.warnings.join(' ')} multiline w={280} withArrow>
                            <IconAlertTriangle size={16} color="var(--mantine-color-orange-6)" aria-label="Warning" />
                          </Tooltip>
                        )}
                      </Group>
                    </Table.Td>
                    <Table.Td>
                      <Text size="sm" ff="monospace">
                        {n.username}@{n.host}
                        {n.port !== 22 && `:${n.port}`}
                      </Text>
                      <Text size="xs" c="dimmed">
                        {authLabels[n.auth_method]}
                        {n.public_host && ` · public ${n.public_host}`}
                      </Text>
                    </Table.Td>
                    <Table.Td>
                      <NodeStatusBadge node={n} />
                    </Table.Td>
                    <Table.Td onClick={(e) => e.stopPropagation()}>
                      {n.cluster_id ? (
                        <Anchor component={Link} to={`/clusters/${n.cluster_id}`} size="sm">
                          {clusterName(n.cluster_id) ?? '…'}
                        </Anchor>
                      ) : (
                        <Text size="sm" c="dimmed">
                          —
                        </Text>
                      )}
                    </Table.Td>
                    <Table.Td>
                      <K3sBadge node={n} />
                    </Table.Td>
                    <Table.Td>{n.facts.os ?? '—'}</Table.Td>
                    <Table.Td>
                      {n.facts.cpus ? `${n.facts.cpus} vCPU / ${formatMemory(n.facts.memory_mb) ?? '?'}` : '—'}
                    </Table.Td>
                    <Table.Td>
                      <NodeActions node={n} onEditAccess={setEditing} />
                    </Table.Td>
                  </Table.Tr>
                ))}
              </Table.Tbody>
            </Table>
          </Table.ScrollContainer>
        </Card>
      )}

      <ImportedNodes />
      <ImportedSection kind="server" />

      <AddNodeModal opened={addOpened} onClose={add.close} />
      <EditAccessModal node={editing} onClose={() => setEditing(null)} />
    </Stack>
  )
}
