import { useComputedColorScheme } from '@mantine/core'
import {
  Background,
  Controls,
  MiniMap,
  ReactFlow,
  useReactFlow,
  type NodeTypes,
} from '@xyflow/react'
import type { DragEvent } from 'react'

import type { ResourceType } from '../api'
import { DRAG_MIME } from '../resources'
import { useGraph } from '../store'
import { ResourceNodeView } from './ResourceNodeView'

const nodeTypes: NodeTypes = { resource: ResourceNodeView }

export function Canvas() {
  const { nodes, edges, onNodesChange, onEdgesChange, onConnect, addResource, select } = useGraph()
  const { screenToFlowPosition } = useReactFlow()
  const colorScheme = useComputedColorScheme('light')

  const onDragOver = (e: DragEvent) => {
    if (e.dataTransfer.types.includes(DRAG_MIME)) {
      e.preventDefault()
      e.dataTransfer.dropEffect = 'move'
    }
  }

  const onDrop = (e: DragEvent) => {
    const raw = e.dataTransfer.getData(DRAG_MIME)
    if (!raw) return
    e.preventDefault()
    const type = JSON.parse(raw) as ResourceType
    addResource(type, screenToFlowPosition({ x: e.clientX, y: e.clientY }))
  }

  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={nodeTypes}
      onNodesChange={onNodesChange}
      onEdgesChange={onEdgesChange}
      onConnect={onConnect}
      onDragOver={onDragOver}
      onDrop={onDrop}
      onNodeClick={(_, node) => select(node.id)}
      onPaneClick={() => select(null)}
      forceColorMode={colorScheme}
      fitView
    >
      <Background />
      <Controls />
      <MiniMap pannable zoomable />
    </ReactFlow>
  )
}
