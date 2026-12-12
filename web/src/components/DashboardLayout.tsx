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
  Title,
  UnstyledButton,
  useComputedColorScheme,
  useMantineColorScheme,
} from '@mantine/core'
import { useDisclosure } from '@mantine/hooks'
import {
  IconApps,
  IconChevronUp,
  IconCloud,
  IconDatabase,
  IconKey,
  IconLayoutDashboard,
  IconLogout,
  IconMoon,
  IconServer,
  IconSettings,
  IconStack2,
  IconSun,
  IconTopologyStar3,
} from '@tabler/icons-react'
import { Link as RouterLink, matchPath, Outlet, useLocation, useNavigate } from 'react-router'

import { useCurrentUser, useLogout } from '../auth'

const navItems = [
  { to: '/', label: 'Overview', icon: IconLayoutDashboard, end: true },
  { to: '/nodes', label: 'Nodes', icon: IconServer },
  { to: '/clusters', label: 'Clusters', icon: IconTopologyStar3 },
  { to: '/platform', label: 'Platform', icon: IconStack2 },
  { to: '/apps', label: 'Apps', icon: IconApps },
  { to: '/databases', label: 'Databases', icon: IconDatabase },
  { to: '/secrets', label: 'Secrets', icon: IconKey },
  { to: '/settings', label: 'Settings', icon: IconSettings },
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
            <IconCloud size={24} />
            <Title order={4}>minikloud</Title>
          </Group>
          <ColorSchemeToggle />
        </Group>
      </AppShell.Header>

      <AppShell.Navbar p="sm">
        <AppShell.Section grow component={ScrollArea}>
          {navItems.map(({ to, label, icon: Icon, end }) => (
            <NavLink
              key={to}
              component={RouterLink}
              to={to}
              label={label}
              active={matchPath({ path: to, end: end ?? false }, pathname) !== null}
              leftSection={<Icon size={18} stroke={1.6} />}
              variant="light"
              onClick={close}
              style={{ borderRadius: 'var(--mantine-radius-md)' }}
            />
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
