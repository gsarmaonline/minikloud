import { createBrowserRouter, Navigate, RouterProvider, useParams } from 'react-router'

import { DashboardLayout } from './components/DashboardLayout'
import { RequireAuth } from './components/RequireAuth'
import { LoginPage } from './pages/LoginPage'
import { OverviewPage } from './pages/OverviewPage'

const router = createBrowserRouter([
  { path: '/login', element: <LoginPage /> },
  {
    path: '/',
    element: (
      <RequireAuth>
        <DashboardLayout />
      </RequireAuth>
    ),
    children: [
      { index: true, element: <OverviewPage /> },
      { path: 'nodes/:id', lazy: async () => ({ Component: (await import('./pages/NodeDetailPage')).NodeDetailPage }) },
      { path: 'nodes', lazy: async () => ({ Component: (await import('./pages/NodesPage')).NodesPage }) },
      { path: 'clusters', lazy: async () => ({ Component: (await import('./pages/ClustersPage')).ClustersPage }) },
      { path: 'clusters/imported/:id', lazy: async () => ({ Component: (await import('./pages/ImportedClusterPage')).ImportedClusterPage }) },
      { path: 'clusters/:id', lazy: async () => ({ Component: (await import('./pages/ClusterDetailPage')).ClusterDetailPage }) },
      { path: 'clusters/:clusterId/platform/:name', lazy: async () => ({ Component: (await import('./pages/ComponentPage')).ComponentPage }) },
      // The platform belongs to a cluster; these old addresses lead to it.
      { path: 'platform', element: <Navigate to="/clusters" replace /> },
      { path: 'platform/:clusterId/:name', element: <OldComponentLink /> },
      { path: 'apps', lazy: async () => ({ Component: (await import('./pages/AppsPage')).AppsPage }) },
      { path: 'apps/import', lazy: async () => ({ Component: (await import('./pages/ImportAppPage')).ImportAppPage }) },
      { path: 'apps/:id', lazy: async () => ({ Component: (await import('./pages/AppDetailPage')).AppDetailPage }) },
      { path: 'apps/:id/data/:name', lazy: async () => ({ Component: (await import('./pages/DataPage')).DataPage }) },
      { path: 'storage', lazy: async () => ({ Component: (await import('./pages/StoragePage')).StoragePage }) },
      { path: 'secrets', lazy: async () => ({ Component: (await import('./pages/SecretsPage')).SecretsPage }) },
      // Each part of the settings is a page of its own, listed in the sidebar.
      { path: 'settings', element: <Navigate to="/settings/cloud-accounts" replace /> },
      { path: 'settings/cloud-accounts', lazy: async () => ({ Component: (await import('./components/settings/CloudAccountsCard')).CloudAccountsCard }) },
      { path: 'settings/tailscale', lazy: async () => ({ Component: (await import('./components/settings/TailscaleCard')).TailscaleCard }) },
      { path: 'settings/api-tokens', lazy: async () => ({ Component: (await import('./components/settings/ApiTokensCard')).ApiTokensCard }) },
      { path: 'settings/metrics', lazy: async () => ({ Component: (await import('./components/MetricsCard')).MetricsCard }) },
      { path: 'settings/git-sync', lazy: async () => ({ Component: (await import('./components/GitSyncCard')).GitSyncCard }) },
    ],
  },
  { path: 'databases', element: <Navigate to="/storage" replace /> },
  { path: '*', element: <Navigate to="/" replace /> },
])

/** /platform/3/argo-cd is now /clusters/3/platform/argo-cd. */
function OldComponentLink() {
  const { clusterId, name } = useParams()
  return <Navigate to={`/clusters/${clusterId}/platform/${name}`} replace />
}

export default function App() {
  return <RouterProvider router={router} />
}
