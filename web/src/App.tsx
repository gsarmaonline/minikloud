import {
  ActionIcon,
  AppShell,
  Group,
  NavLink,
  Title,
  useComputedColorScheme,
  useMantineColorScheme,
} from '@mantine/core'
import {
  IconCloud,
  IconHistory,
  IconMoon,
  IconPencil,
  IconSitemap,
  IconSun,
  IconTable,
  type Icon,
} from '@tabler/icons-react'
import { BrowserRouter, Navigate, NavLink as RouterNavLink, Route, Routes } from 'react-router'

import { ResourceDrawer } from './components/ResourceDrawer'
import { ScanControl } from './components/ScanControl'
import { DesignerPage } from './pages/DesignerPage'
import { GraphPage } from './pages/GraphPage'
import { InventoryPage } from './pages/InventoryPage'
import { ScansPage } from './pages/ScansPage'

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

const nav: { to: string; label: string; icon: Icon }[] = [
  { to: '/inventory', label: 'Inventory', icon: IconTable },
  { to: '/graph', label: 'Graph', icon: IconSitemap },
  { to: '/scans', label: 'Scans', icon: IconHistory },
  { to: '/designer', label: 'Designer', icon: IconPencil },
]

function Nav() {
  return (
    <>
      {nav.map(({ to, label, icon: Icon }) => (
        <RouterNavLink key={to} to={to} style={{ textDecoration: 'none', color: 'inherit' }}>
          {({ isActive }) => <NavLink component="span" label={label} active={isActive} leftSection={<Icon size={18} />} />}
        </RouterNavLink>
      ))}
    </>
  )
}

export default function App() {
  return (
    <BrowserRouter>
      <AppShell header={{ height: 52 }} navbar={{ width: 200, breakpoint: 'sm' }} padding={0}>
        <AppShell.Header px="md">
          <Group h="100%" justify="space-between">
            <Group gap="xs">
              <IconCloud size={22} />
              <Title order={4}>minikloud</Title>
            </Group>
            <Group gap="sm">
              <ScanControl />
              <ColorSchemeToggle />
            </Group>
          </Group>
        </AppShell.Header>

        <AppShell.Navbar p="xs">
          <Nav />
        </AppShell.Navbar>

        <AppShell.Main h="100dvh">
          <Routes>
            <Route path="/" element={<Navigate to="/inventory" replace />} />
            <Route path="/inventory" element={<InventoryPage />} />
            <Route path="/graph" element={<GraphPage />} />
            <Route path="/scans" element={<ScansPage />} />
            <Route path="/designer" element={<DesignerPage />} />
            <Route path="*" element={<Navigate to="/inventory" replace />} />
          </Routes>
        </AppShell.Main>
      </AppShell>
      <ResourceDrawer />
    </BrowserRouter>
  )
}
