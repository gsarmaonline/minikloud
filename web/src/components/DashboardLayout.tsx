import {
  ActionIcon,
  AppShell,
  Avatar,
  Burger,
  Group,
  Menu,
  NavLink,
  ScrollArea,
  Text,
  UnstyledButton,
  useComputedColorScheme,
  useMantineColorScheme,
} from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import {
  IconApps,
  IconChartLine,
  IconChevronUp,
  IconCloud,
  IconDatabase,
  IconGitBranch,
  IconKey,
  IconLayoutDashboard,
  IconLock,
  IconLogout,
  IconMoon,
  IconNetwork,
  IconServer,
  IconSun,
  IconTopologyStar3,
  type Icon,
} from '@tabler/icons-react'
import { Link as RouterLink, matchPath, Outlet, useLocation, useNavigate } from 'react-router'

import { useCurrentUser, useLogout } from '../auth'
import { Logo } from './Logo'

type NavItem = { to: string; label: string; icon: Icon; end?: boolean }

const navGroups: { label?: string; items: NavItem[] }[] = [
  {
    items: [
      { to: '/', label: 'Overview', icon: IconLayoutDashboard, end: true },
      { to: '/apps', label: 'Apps', icon: IconApps },
      { to: '/storage', label: 'Storage', icon: IconDatabase },
      { to: '/secrets', label: 'Secrets', icon: IconKey },
    ],
  },
  {
    label: 'Infrastructure',
    items: [
      { to: '/clusters', label: 'Clusters', icon: IconTopologyStar3 },
      { to: '/nodes', label: 'Nodes', icon: IconServer },
    ],
  },
  {
    label: 'Settings',
    items: [
      { to: '/settings/cloud-accounts', label: 'Cloud accounts', icon: IconCloud },
      { to: '/settings/tailscale', label: 'Tailscale', icon: IconNetwork },
      { to: '/settings/api-tokens', label: 'API tokens', icon: IconLock },
      { to: '/settings/metrics', label: 'Metrics', icon: IconChartLine },
      { to: '/settings/git-sync', label: 'Git sync', icon: IconGitBranch },
    ],
  },
]

function ColorSchemeToggle() {
  const { setColorScheme } = useMantineColorScheme()
  const computed = useComputedColorScheme('light')
  return (
    <ActionIcon
      variant="default"
      aria-label="Toggle color scheme"
      onClick={() => setColorScheme(computed === 'dark' ? 'light' : 'dark')}
    >
      {computed === 'dark' ? <IconSun size={18} /> : <IconMoon size={18} />}
    </ActionIcon>
  )
}

function UserMenu() {
  const { data: user } = useCurrentUser()
  const logout = useLogout()
  const navigate = useNavigate()
  if (!user) return null

  return (
    <Menu position="top-start" width="target" withinPortal>
      <Menu.Target>
        <UnstyledButton w="100%" p="xs" style={{ borderRadius: 'var(--mantine-radius-md)' }}>
          <Group gap="sm" wrap="nowrap">
            <Avatar radius="xl" size="sm" color="initials" name={user.username} />
            <Text size="sm" fw={500} style={{ flex: 1 }} truncate>
              {user.username}
            </Text>
            <IconChevronUp size={14} />
          </Group>
        </UnstyledButton>
      </Menu.Target>
      <Menu.Dropdown>
        <Menu.Item
          leftSection={<IconLogout size={16} />}
          onClick={() =>
            logout.mutate(undefined, { onSettled: () => navigate('/login', { replace: true }) })
          }
        >
          Sign out
        </Menu.Item>
      </Menu.Dropdown>
    </Menu>
  )
}

export function DashboardLayout() {
  const [opened, { toggle, close }] = useDisclosure()
  const { pathname } = useLocation()

  return (
    <AppShell
      header={{ height: 56 }}
      navbar={{ width: 240, breakpoint: 'sm', collapsed: { mobile: !opened } }}
      padding="lg"
    >
      <AppShell.Header px="md">
        <Group h="100%" justify="space-between">
          <Group gap="xs">
            <Burger opened={opened} onClick={toggle} hiddenFrom="sm" size="sm" />
            <Logo />
          </Group>
          <ColorSchemeToggle />
        </Group>
      </AppShell.Header>

      <AppShell.Navbar p="sm">
        <AppShell.Section grow component={ScrollArea}>
          {navGroups.map((group, i) => (
            <div key={group.label ?? i}>
              {group.label && (
                <Text size="xs" fw={600} c="dimmed" tt="uppercase" px="sm" mt="lg" mb={4} style={{ letterSpacing: '0.05em' }}>
                  {group.label}
                </Text>
              )}
              {group.items.map(({ to, label, icon: ItemIcon, end }) => (
                <NavLink
                  key={to}
                  component={RouterLink}
                  to={to}
                  label={label}
                  active={matchPath({ path: to, end: end ?? false }, pathname) !== null}
                  leftSection={<ItemIcon size={18} stroke={1.6} />}
                  variant="light"
                  onClick={close}
                  style={{ borderRadius: 'var(--mantine-radius-md)' }}
                />
              ))}
            </div>
          ))}
        </AppShell.Section>
        <AppShell.Section>
          <UserMenu />
        </AppShell.Section>
      </AppShell.Navbar>

      <AppShell.Main>
        <Outlet />
      </AppShell.Main>
    </AppShell>
  )
}
