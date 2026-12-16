import { Alert, Badge, Button, Checkbox, Group, Loader, Modal, MultiSelect, ScrollArea, Select, Stack, Table, Text, TextInput } from '@mantine/core'
import { IconSearch } from '@tabler/icons-react'
import { useMemo, useState } from 'react'
import { Link } from 'react-router'

import type { ImportKind } from '../../api'
import { useCloudAccounts } from '../../clusters'
import { useCreateImports, useDiscover } from '../../imports'

type Props = {
  kind: ImportKind
  /** What is being imported, in the plural: "buckets". */
  what: string
  /** The providers this kind can be imported from. */
  providers: string[]
  opened: boolean
  onClose: () => void
}

/** Picks things that already exist in a cloud account, to show them in minikloud. */
export function ImportModal({ kind, what, providers, opened, onClose }: Props) {
  return (
    <Modal opened={opened} onClose={onClose} title={`Import ${what} from a cloud account`} size="xl">
      {opened && <Picker kind={kind} what={what} providers={providers} onClose={onClose} />}
    </Modal>
  )
}

function Picker({ kind, what, providers, onClose }: Omit<Props, 'opened'>) {
  const accounts = useCloudAccounts()
  const usable = (accounts.data ?? []).filter((a) => providers.includes(a.provider))
  const [pickedAccount, setPickedAccount] = useState<string | null>(null)
  const account = pickedAccount ?? (usable.length === 1 ? String(usable[0].id) : null)
  const accountId = account ? Number(account) : null

  const found = useDiscover(accountId, kind)
  const create = useCreateImports(kind)
  const [regions, setRegions] = useState<string[]>([])
  const [tags, setTags] = useState<string[]>([])
  const [search, setSearch] = useState('')
  const [picked, setPicked] = useState<Set<string>>(new Set())

  const items = useMemo(() => found.data?.items ?? [], [found.data])
  const regionOptions = useMemo(() => [...new Set(items.map((i) => i.region).filter(Boolean))].sort(), [items])
  const tagOptions = useMemo(
    () => [...new Set(items.flatMap((i) => Object.entries(i.tags).map(([k, v]) => `${k}=${v}`)))].sort(),
    [items],
  )
  const shown = items.filter(
    (i) =>
      (regions.length === 0 || regions.includes(i.region)) &&
      // Every chosen tag has to be on the item. A tag's key may itself contain "=".
      tags.every((t) => Object.entries(i.tags).some(([k, v]) => `${k}=${v}` === t)) &&
      i.name.toLowerCase().includes(search.trim().toLowerCase()),
  )
  const pickable = shown.filter((i) => !i.imported)
  const pickedShown = pickable.filter((i) => picked.has(i.id)).length

  if (accounts.isLoading) return <Loader size="sm" />
  if (usable.length === 0)
    return (
      <Text size="sm">
        There is no cloud account to import {what} from. Add {providers.includes('hetzner') ? 'an AWS or Hetzner account' : 'an AWS account'} in{' '}
        <Link to="/settings/cloud-accounts">Settings → Cloud accounts</Link>. A read-only one is enough.
      </Text>
    )

  const toggle = (ids: string[], on: boolean) =>
    setPicked((old) => {
      const next = new Set(old)
      ids.forEach((id) => (on ? next.add(id) : next.delete(id)))
      return next
    })

  return (
    <Stack gap="sm">
      <Select
        label="Account"
        placeholder="Choose an account"
        value={account}
        data={usable.map((a) => ({ value: String(a.id), label: a.name }))}
        onChange={(v) => {
          setPickedAccount(v)
          setPicked(new Set())
          setRegions([])
          setTags([])
        }}
        allowDeselect={false}
      />
      {accountId !== null && found.isLoading && (
        <Group gap="xs">
          <Loader size="sm" />
          <Text size="sm" c="dimmed">
            Looking for {what}…
          </Text>
        </Group>
      )}
      {found.error && <Alert color="red">{found.error.message}</Alert>}
      {found.data && (
        <>
          {found.data.warning && <Alert color="yellow">{found.data.warning}</Alert>}
          <Group grow align="flex-start">
            <MultiSelect label="Region" placeholder={regions.length ? '' : 'All regions'} data={regionOptions} value={regions} onChange={setRegions} clearable searchable />
            <MultiSelect label="Tags" placeholder={tags.length ? '' : tagOptions.length ? 'Any tags' : 'No tags'} data={tagOptions} value={tags} onChange={setTags} clearable searchable disabled={tagOptions.length === 0} />
          </Group>
          <TextInput placeholder="Search by name" aria-label="Search by name" leftSection={<IconSearch size={16} />} value={search} onChange={(e) => setSearch(e.currentTarget.value)} />
          {shown.length === 0 ? (
            <Text size="sm" c="dimmed" ta="center" py="md">
              {items.length === 0 ? `This account has no ${what}.` : `No ${what} match these filters.`}
            </Text>
          ) : (
            <ScrollArea.Autosize mah={340}>
              <Table verticalSpacing="xs" stickyHeader>
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th w={36}>
                      <Checkbox
                        aria-label="Select all shown"
                        disabled={pickable.length === 0}
                        checked={pickable.length > 0 && pickedShown === pickable.length}
                        indeterminate={pickedShown > 0 && pickedShown < pickable.length}
                        onChange={() => toggle(pickable.map((i) => i.id), pickedShown < pickable.length)}
                      />
                    </Table.Th>
                    <Table.Th>Name</Table.Th>
                    <Table.Th>Region</Table.Th>
                    <Table.Th>Tags</Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {shown.map((i) => (
                    <Table.Tr key={i.id}>
                      <Table.Td>
                        <Checkbox aria-label={`Select ${i.name}`} disabled={i.imported} checked={i.imported || picked.has(i.id)} onChange={(e) => toggle([i.id], e.currentTarget.checked)} />
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm">{i.name}</Text>
                        {i.details && Object.keys(i.details).length > 0 && (
                          <Text size="xs" c="dimmed">
                            {['engine', 'type', 'size', 'state', 'description'].map((f) => i.details?.[f]).filter(Boolean).join(' · ')}
                          </Text>
                        )}
                        {i.imported && (
                          <Text size="xs" c="dimmed">
                            already imported
                          </Text>
                        )}
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm" c="dimmed">
                          {i.region}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        <Group gap={4}>
                          {Object.entries(i.tags).map(([k, v]) => (
                            <Badge key={k} variant="light" color="gray" tt="none">
                              {k}={v}
                            </Badge>
                          ))}
                        </Group>
                      </Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            </ScrollArea.Autosize>
          )}
        </>
      )}
      <Text size="xs" c="dimmed">
        Importing only reads from the account. Nothing there is changed.
        {picked.size > pickedShown && ` ${picked.size - pickedShown} selected ${picked.size - pickedShown === 1 ? 'is' : 'are'} hidden by the filters.`}
      </Text>
      <Group justify="flex-end">
        <Button variant="default" onClick={onClose}>
          Cancel
        </Button>
        <Button disabled={picked.size === 0 || accountId === null} loading={create.isPending} onClick={() => create.mutate({ accountId: accountId!, ids: [...picked] }, { onSuccess: onClose })}>
          {picked.size > 0 ? `Import ${picked.size}` : 'Import'}
        </Button>
      </Group>
    </Stack>
  )
}
