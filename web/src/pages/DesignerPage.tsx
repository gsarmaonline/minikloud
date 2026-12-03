import { Box, Flex, ScrollArea } from '@mantine/core'
import { ReactFlowProvider } from '@xyflow/react'

import { Canvas } from '../components/Canvas'
import { Inspector } from '../components/Inspector'
import { Palette } from '../components/Palette'

const border = '1px solid var(--mantine-color-default-border)'

export function DesignerPage() {
  return (
    <Flex h="100%">
      <ScrollArea w={260} p="sm" style={{ borderRight: border, flexShrink: 0 }}>
        <Palette />
      </ScrollArea>
      <Box style={{ flex: 1, minWidth: 0 }}>
        <ReactFlowProvider>
          <Canvas />
        </ReactFlowProvider>
      </Box>
      <Box w={300} p="sm" style={{ borderLeft: border, flexShrink: 0 }}>
        <Inspector />
      </Box>
    </Flex>
  )
}
