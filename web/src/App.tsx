import { createBrowserRouter, Navigate, RouterProvider } from 'react-router'

import { AppDetailPage } from './pages/AppDetailPage'
import { AppsPage } from './pages/AppsPage'
import { ClusterDetailPage } from './pages/ClusterDetailPage'
import { ClustersPage } from './pages/ClustersPage'
import { DashboardLayout } from './components/DashboardLayout'
import { RequireAuth } from './components/RequireAuth'
import { ImportAppPage } from './pages/ImportAppPage'
import { LoginPage } from './pages/LoginPage'
import { NodesPage } from './pages/NodesPage'
import { OverviewPage } from './pages/OverviewPage'
import { PlaceholderPage } from './pages/PlaceholderPage'
import { PlatformPage } from './pages/PlatformPage'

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
      { path: 'nodes', element: <NodesPage /> },
      { path: 'clusters', element: <ClustersPage /> },
      { path: 'clusters/:id', element: <ClusterDetailPage /> },
      { path: 'platform', element: <PlatformPage /> },
      { path: 'apps', element: <AppsPage /> },
      { path: 'apps/import', element: <ImportAppPage /> },
      { path: 'apps/:id', element: <AppDetailPage /> },
      {
        path: 'databases',
        element: (
          <PlaceholderPage title="Databases" description="Your managed databases will appear here." />
        ),
      },
      {
        path: 'settings',
        element: <PlaceholderPage title="Settings" description="Account and platform settings." />,
      },
    ],
  },
  { path: '*', element: <Navigate to="/" replace /> },
])

export default function App() {
  return <RouterProvider router={router} />
}
