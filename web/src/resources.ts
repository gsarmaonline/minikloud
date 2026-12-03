import {
  IconContainer,
  IconDatabase,
  IconNetwork,
  IconServer2,
  IconSitemap,
  type Icon,
} from '@tabler/icons-react'

import type { ResourceKind } from './api'

export const kindStyle: Record<ResourceKind, { icon: Icon; color: string }> = {
  vpc: { icon: IconNetwork, color: 'blue' },
  subnet: { icon: IconSitemap, color: 'cyan' },
  eks_cluster: { icon: IconContainer, color: 'orange' },
  eks_nodegroup: { icon: IconServer2, color: 'yellow' },
  rds_instance: { icon: IconDatabase, color: 'grape' },
}

// MIME type used to carry a ResourceType through HTML5 drag-and-drop.
export const DRAG_MIME = 'application/x-minikloud-resource'
