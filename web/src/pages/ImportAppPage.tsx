import {
  ActionIcon,
  Alert,
  Badge,
  Button,
  Card,
  FileInput,
  Group,
  List,
  Select,
  Stack,
  Text,
  Textarea,
  TextInput,
  Title,
} from '@mantine/core'
import { IconArrowLeft, IconX } from '@tabler/icons-react'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'

import type { ComposeImport, Finding } from '../api'
import { useCreateApp, useEnvironments, useImportCompose } from '../apps'
import { useClusters } from '../clusters'

const dispositionBadge: Record<Finding['disposition'], { label: string; color: string }> = {
  mapped: { label: 'Mapped', color: 'green' },
  changed: { label: 'Changed', color: 'blue' },
  needs_input: { label: 'Needs input', color: 'orange' },
  unsupported: { label: 'Unsupported', color: 'red' },
}

// What needs attention comes first.
const rank = (f: Finding) => (f.blocker ? 0 : f.disposition === 'needs_input' ? 1 : f.disposition === 'unsupported' ? 2 : f.disposition === 'changed' ? 3 : 4)

/** Parses KEY=value lines of an .env file. Comments and blank lines are skipped. */
function parseEnv(text: string): Record<string, string> {
  const env: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const i = line.indexOf('=')
    if (i < 1) continue
    let value = line.slice(i + 1).trim()
    if (/^(".*"|'.*')$/.test(value)) value = value.slice(1, -1)
    env[line.slice(0, i).trim()] = value
  }
  return env
}

function Findings({ findings }: { findings: Finding[] }) {
  const sorted = [...findings].sort((a, b) => rank(a) - rank(b))
  if (sorted.length === 0) return <Text size="sm" c="dimmed">Nothing to report.</Text>
  return (
    <List spacing="sm" listStyleType="none" center={false}>
      {sorted.map((f, i) => {
        const badge = dispositionBadge[f.disposition]
        return (
          <List.Item key={i}>
            <Group gap="xs" wrap="nowrap" align="flex-start">
              <Badge color={f.blocker ? 'red' : badge.color} variant="light" style={{ flexShrink: 0 }}>
                {f.blocker ? 'Blocker' : badge.label}
              </Badge>
              <div>
                <Text size="sm">
                  <Text span ff="monospace" size="sm" c="dimmed">
                    {f.service ? `${f.service} · ${f.field}` : f.field}
                  </Text>{' '}
                  {f.summary}
                </Text>
                {f.reason && (
                  <Text size="xs" c="dimmed">
                    {f.reason}
                  </Text>
                )}
              </div>
            </Group>
          </List.Item>
        )
      })}
    </List>
  )
}

export function ImportAppPage() {
  const navigate = useNavigate()
  const importer = useImportCompose()
  const create = useCreateApp()
  const { data: clusters } = useClusters()
  const { data: envs } = useEnvironments()
  const [environment, setEnvironment] = useState<string | null>(null)

  const [name, setName] = useState('')
  const [file, setFile] = useState('')
  const [dotenv, setDotenv] = useState('')
  // Files the compose file refers to: env files, extended files, bind-mounted
  // config. The path is relative to the compose file, as it is written there.
  const [extras, setExtras] = useState<{ path: string; content: string }[]>([])
  const [result, setResult] = useState<ComposeImport | null>(null)
  const [spec, setSpec] = useState('')
  const [clusterId, setClusterId] = useState<string | null>(null)

  const convert = () =>
    importer.mutate(
      {
        name: name.trim() || undefined,
        files: [{ name: 'compose.yaml', content: file }],
        env: dotenv.trim() ? parseEnv(dotenv) : undefined,
        extra: extras.length > 0 ? Object.fromEntries(extras.map((x) => [x.path.trim(), x.content])) : undefined,
      },
      {
        onSuccess: (r) => {
          setResult(r)
          setSpec(r.spec)
        },
      },
    )

  const blocked = result?.findings.some((f) => f.blocker) ?? false
  const clusterOptions = (clusters ?? []).map((c) => ({
    value: String(c.id),
    label: c.servers > 0 ? c.name : `${c.name} (no k3s yet)`,
  }))

  return (
    <Stack>
      <Group>
        <Button component={Link} to="/apps" variant="subtle" color="gray" leftSection={<IconArrowLeft size={16} />}>
          Apps
        </Button>
      </Group>
      <div>
        <Title order={2}>Import from compose</Title>
        <Text c="dimmed">Convert a docker-compose file to an app. Nothing is deployed yet.</Text>
      </div>

      {result === null ? (
        <Card withBorder padding="lg">
          <Stack>
            <TextInput
              label="App name"
              description="Optional. Defaults to the name in the compose file."
              placeholder="shop"
              value={name}
              onChange={(e) => setName(e.currentTarget.value)}
            />
            <Textarea
              label="docker-compose.yaml"
              placeholder={'services:\n  web:\n    image: ghcr.io/acme/web:1\n    ports: ["8000:8000"]'}
              autosize
              minRows={12}
              maxRows={30}
              styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)', fontSize: 13 } }}
              value={file}
              onChange={(e) => setFile(e.currentTarget.value)}
            />
            <Textarea
              label=".env"
              description="Optional. Fills ${VARIABLES} in the compose file."
              autosize
              minRows={3}
              maxRows={10}
              styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)', fontSize: 13 } }}
              value={dotenv}
              onChange={(e) => setDotenv(e.currentTarget.value)}
            />
            <Stack gap="xs">
              <FileInput
                label="Other files"
                description="Files the compose file refers to: env_file, extends, and bind-mounted config. Text files only."
                placeholder="Choose files"
                multiple
                clearable
                value={[]}
                onChange={async (files) => {
                  const read = await Promise.all(files.map(async (f) => ({ path: f.name, content: await f.text() })))
                  setExtras((prev) => [...prev, ...read])
                }}
              />
              {extras.map((x, i) => (
                <Group key={i} gap="xs" wrap="nowrap" align="flex-end">
                  <TextInput
                    label={i === 0 ? 'Path in the compose file' : undefined}
                    aria-label="Path in the compose file"
                    style={{ flex: 1 }}
                    value={x.path}
                    onChange={(e) =>
                      setExtras((prev) => prev.map((y, j) => (j === i ? { ...y, path: e.currentTarget.value } : y)))
                    }
                    description={i === 0 ? undefined : undefined}
                  />
                  <Text size="xs" c="dimmed" w={70} ta="right">
                    {x.content.length} chars
                  </Text>
                  <ActionIcon
                    variant="subtle"
                    color="gray"
                    aria-label={`Remove ${x.path}`}
                    onClick={() => setExtras((prev) => prev.filter((_, j) => j !== i))}
                  >
                    <IconX size={16} />
                  </ActionIcon>
                </Group>
              ))}
              {extras.length > 0 && (
                <Text size="xs" c="dimmed">
                  Set each path to exactly how the compose file writes it, for example <code>./config/app.conf</code>
                  . The review lists anything it still could not read.
                </Text>
              )}
            </Stack>
            <Group justify="flex-end">
              <Button onClick={convert} loading={importer.isPending} disabled={file.trim() === ''}>
                Convert
              </Button>
            </Group>
          </Stack>
        </Card>
      ) : (
        <>
          <Card withBorder padding="lg">
            <Stack>
              <Group justify="space-between">
                <Text fw={600}>Review</Text>
                <Button variant="subtle" size="xs" onClick={() => setResult(null)}>
                  Edit the compose file
                </Button>
              </Group>
              {blocked && (
                <Alert color="red" title="This app cannot be deployed as it is">
                  A blocker is a compose feature minikloud does not support. Change the compose file and convert
                  again.
                </Alert>
              )}
              <Findings findings={result.findings} />
            </Stack>
          </Card>

          <Card withBorder padding="lg">
            <Stack>
              <div>
                <Text fw={600}>App spec</Text>
                <Text size="sm" c="dimmed">
                  You can edit it before creating the app, and later. Secret values are kept by minikloud and are
                  not shown again.
                </Text>
              </div>
              {!result.deployable && !blocked && result.problem && (
                <Alert color="orange" title="Not ready to deploy">
                  {result.problem}. You can create the app now and finish the spec on the next page.
                </Alert>
              )}
              <Textarea
                aria-label="App spec"
                autosize
                minRows={10}
                maxRows={32}
                styles={{ input: { fontFamily: 'var(--mantine-font-family-monospace)', fontSize: 13 } }}
                value={spec}
                onChange={(e) => setSpec(e.currentTarget.value)}
              />
              <Group justify="space-between" align="flex-end">
                <Group align="flex-end">
                  <Select
                    label="Environment"
                    placeholder="None"
                    clearable
                    data={(envs ?? []).map((e) => e.name)}
                    value={environment}
                    onChange={(v) => {
                      setEnvironment(v)
                      const def = envs?.find((e) => e.name === v)?.cluster_id
                      if (def) setClusterId(String(def))
                    }}
                    w={180}
                  />
                  <Select
                    label="Cluster"
                    placeholder="Choose a cluster"
                    data={clusterOptions}
                    value={clusterId}
                    onChange={setClusterId}
                    w={280}
                  />
                </Group>
                <Button
                  disabled={blocked || clusterId === null || spec.trim() === ''}
                  loading={create.isPending}
                  onClick={() =>
                    create.mutate(
                      { clusterId: Number(clusterId), spec, environment: environment ?? undefined },
                      { onSuccess: (app) => navigate(`/apps/${app.id}`) },
                    )
                  }
                >
                  Create app
                </Button>
              </Group>
            </Stack>
          </Card>
        </>
      )}
    </Stack>
  )
}
