import { ImportedSection } from '../components/imports/ImportedSection'
import {
  Alert,
  Badge,
  Button,
  Card,
  Group,
  Loader,
  Modal,
  SegmentedControl,
  Stack,
  Table,
  Text,
  Textarea,
  TextInput,
  Title,
} from '@mantine/core'
import { useForm } from '@mantine/form'
import { useDisclosure } from '@mantine/hooks'
import { IconPlus, IconTopologyStar3 } from '@tabler/icons-react'
import { Link, useNavigate } from 'react-router'

import { useApps } from '../apps'
import { useClusters, useCreateCluster } from '../clusters'

function CreateClusterModal({ opened, onClose }: { opened: boolean; onClose: () => void }) {
  const create = useCreateCluster()
  const navigate = useNavigate()
  const form = useForm({
    mode: 'uncontrolled',
    initialValues: { name: '', kind: 'k3s' as 'k3s' | 'kubeconfig', kubeconfig: '' },
    validate: {
      kubeconfig: (v, values) =>
        values.kind === 'kubeconfig' && v.trim() === '' ? 'Paste the kubeconfig of the cluster' : null,
      name: (v) =>
        /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(v.trim())
          ? null
          : 'Lowercase letters, digits, and hyphens',
    },
  })
  const close = () => {
    form.reset()
    onClose()
  }
  return (
    <Modal opened={opened} onClose={close} title="Create cluster">
      <form
        onSubmit={form.onSubmit(({ name, kind, kubeconfig }) =>
          create.mutate({ name: name.trim(), kind, kubeconfig: kind === 'kubeconfig' ? kubeconfig : undefined }, {
            onSuccess: (c) => {
              close()
              navigate(`/clusters/${c.id}`)
            },
          }),
        )}
      >
        <Stack>
          <SegmentedControl
            fullWidth
            data={[
              { value: 'k3s', label: 'Build with k3s' },
              { value: 'kubeconfig', label: 'Existing cluster' },
            ]}
            value={form.getValues().kind}
            onChange={(v) => form.setFieldValue('kind', v as 'k3s' | 'kubeconfig')}
          />
          <TextInput
            label="Name"
            placeholder="production"
            data-autofocus
            key={form.key('name')}
            {...form.getInputProps('name')}
          />
          {form.getValues().kind === 'k3s' ? (
            <Text size="xs" c="dimmed">
              Next, add nodes to the cluster. The first node you install k3s on becomes the
              server; the others join it as agents.
            </Text>
          ) : (
            <>
              <Textarea
                label="Kubeconfig"
                description="Cluster admin access. Everything must be inside the file: certificates and tokens inline, or an aws, gcloud or az credential helper."
                placeholder="apiVersion: v1&#10;kind: Config&#10;..."
                autosize
                minRows={6}
                maxRows={12}
                styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
                key={form.key('kubeconfig')}
                {...form.getInputProps('kubeconfig')}
              />
              <Text size="xs" c="dimmed">
                minikloud tries it before saving, keeps it sealed, and runs kubectl against it from the host
                it runs on, which needs kubectl installed.
              </Text>
            </>
          )}
          <Group justify="flex-end">
            <Button variant="default" onClick={close}>
              Cancel
            </Button>
            <Button type="submit" loading={create.isPending}>
              Create
            </Button>
          </Group>
        </Stack>
      </form>
    </Modal>
  )
}

export function ClustersPage() {
  const { data: clusters, isPending, isError, error } = useClusters()
  const { data: apps } = useApps()
  const [opened, modal] = useDisclosure()

  return (
    <Stack>
      <Group justify="space-between">
        <div>
          <Title order={2}>Clusters</Title>
          <Text c="dimmed">
            Clusters minikloud builds from your servers with k3s, and existing ones you connect with a kubeconfig.
          </Text>
        </div>
        <Button leftSection={<IconPlus size={16} />} onClick={modal.open}>
          Create cluster
        </Button>
      </Group>

      {isPending && <Loader />}
      {isError && <Alert color="red">{error.message}</Alert>}
      {clusters?.length === 0 && (
        <Card withBorder padding="xl">
          <Stack align="flex-start">
            <Title order={4}>No clusters yet</Title>
            <Text c="dimmed" size="sm">
              A cluster groups nodes into one k3s (Kubernetes) cluster.
            </Text>
            <Button leftSection={<IconPlus size={16} />} onClick={modal.open}>
              Create cluster
            </Button>
          </Stack>
        </Card>
      )}

      {clusters && clusters.length > 0 && (
        <Card withBorder padding={0}>
          <Table.ScrollContainer minWidth={560}>
            <Table verticalSpacing="sm" horizontalSpacing="md" highlightOnHover>
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>Name</Table.Th>
                  <Table.Th>Type</Table.Th>
                  <Table.Th>Nodes</Table.Th>
                  <Table.Th>Apps</Table.Th>
                  <Table.Th>Status</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {clusters.map((c) => {
                  const existing = c.kind === 'kubeconfig'
                  const here = apps?.filter((a) => a.cluster_id === c.id).length
                  return (
                    <Table.Tr key={c.id}>
                      <Table.Td>
                        <Group gap="xs" wrap="nowrap">
                          <IconTopologyStar3 size={18} stroke={1.5} />
                          <Text component={Link} to={`/clusters/${c.id}`} fw={600} size="sm" c="inherit">
                            {c.name}
                          </Text>
                        </Group>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm" c="dimmed">
                          {existing ? 'Existing (kubeconfig)' : 'k3s'}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm" c={existing ? 'dimmed' : undefined}>
                          {existing
                            ? '–'
                            : `${c.node_count} (${c.servers} server, ${c.agents} ${c.agents === 1 ? 'agent' : 'agents'})`}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm">{here ?? '–'}</Text>
                      </Table.Td>
                      <Table.Td>
                        {existing ? (
                          <Badge color="blue" variant="light">
                            existing
                          </Badge>
                        ) : c.servers > 0 ? (
                          <Badge color="green" variant="light">
                            running
                          </Badge>
                        ) : (
                          <Badge color="gray" variant="light">
                            not installed
                          </Badge>
                        )}
                      </Table.Td>
                    </Table.Tr>
                  )
                })}
              </Table.Tbody>
            </Table>
          </Table.ScrollContainer>
        </Card>
      )}

      <ImportedSection kind="cluster" />

      <CreateClusterModal opened={opened} onClose={modal.close} />
    </Stack>
  )
}
