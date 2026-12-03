import {
  ActionIcon,
  AppShell,
  Group,
  Title,
  useComputedColorScheme,
  useMantineColorScheme,
} from '@mantine/core'
import { IconCloud, IconMoon, IconSun } from '@tabler/icons-react'
import { ReactFlowProvider } from '@xyflow/react'

import { Canvas } from './components/Canvas'
import { Inspector } from './components/Inspector'
import { Palette } from './components/Palette'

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

export default function App() {
  return (
    <AppShell
      header={{ height: 52 }}
      navbar={{ width: 260, breakpoint: 'sm' }}
      aside={{ width: 300, breakpoint: 'md' }}
      padding={0}
    >
      <AppShell.Header px="md">
        <Group h="100%" justify="space-between">
          <Group gap="xs">
            <IconCloud size={22} />
            <Title order={4}>minikloud</Title>
          </Group>
          <ColorSchemeToggle />
        </Group>
      </AppShell.Header>

      <AppShell.Navbar p="sm">
        <Palette />
      </AppShell.Navbar>

      <AppShell.Main h="100dvh">
        <ReactFlowProvider>
          <Canvas />
        </ReactFlowProvider>
      </AppShell.Main>

      <AppShell.Aside p="sm">
        <Inspector />
      </AppShell.Aside>
    </AppShell>
  )
}
