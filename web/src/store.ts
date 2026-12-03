import {
  addEdge,
  type Connection,
  type Edge,
  type EdgeChangeset,
  type Node,
  type NodeChangeset,
  type XYPosition,
} from '@xyflow/react'
import { create } from 'zustand'

import type { ResourceType } from './api'

export type ResourceNodeData = {
  type: ResourceType
  name: string
}

export type ResourceNode = Node<ResourceNodeData, 'resource'>

interface GraphState {
  nodes: ResourceNode[]
  edges: Edge[]
  selectedId: string | null
  onNodesChange: (changes: NodeChangeset<ResourceNode>) => void
  onEdgesChange: (changes: EdgeChangeset<Edge>) => void
  onConnect: (connection: Connection) => void
  addResource: (type: ResourceType, position: XYPosition) => void
  rename: (id: string, name: string) => void
  select: (id: string | null) => void
}

let counter = 0

export const useGraph = create<GraphState>((set) => ({
  nodes: [],
  edges: [],
  selectedId: null,
  onNodesChange: (changes) => set((s) => ({ nodes: changes.applyTo(s.nodes) })),
  onEdgesChange: (changes) => set((s) => ({ edges: changes.applyTo(s.edges) })),
  onConnect: (connection) => set((s) => ({ edges: addEdge(connection, s.edges) })),
  addResource: (type, position) => {
    const id = `${type.kind}-${++counter}`
    set((s) => ({
      nodes: [...s.nodes, { id, type: 'resource', position, data: { type, name: id } }],
      selectedId: id,
    }))
  },
  rename: (id, name) =>
    set((s) => ({
      nodes: s.nodes.map((n) => (n.id === id ? { ...n, data: { ...n.data, name } } : n)),
    })),
  select: (id) => set({ selectedId: id }),
}))
