import { onMount } from 'solid-js'
import { AuthGuard } from '~/components/common/AuthGuard'
import { AppShell } from '~/components/shell/AppShell'
import { WorkspaceProvider } from '~/context/WorkspaceContext'
import { scheduleRenderPipelineWarmup } from '~/lib/renderPipelineWarmup'

/**
 * Ensure idle pipeline warmup and persisted-artifact sweeping still run after
 * client-side sign-in from `/login` (where `entry-client.tsx` skipped warmup).
 */
function AuthenticatedWarmup() {
  onMount(scheduleRenderPipelineWarmup)
  return null
}

/**
 * Authenticated app shell. `/` is the group's only route: there is no
 * per-workspace path, so switching workspaces never remounts anything. Which
 * workspace is active lives in `WorkspaceProvider`'s signal, persisted per user
 * to browser storage by `createWorkspaceSwitcher`.
 *
 * This layout renders AppShell directly. The single leaf under `(app)/`
 * returns null and gives the router a match for `/`. To display another leaf's
 * content, the layout must render the router's children.
 *
 * To add such a route: give AppShell back a `children` prop and an arm that
 * renders it for non-workspace paths (`hasWorkspaceDesktopChrome` is the
 * predicate that separates them), then pass `props.children` through below. The
 * arm that used to do this wrapped children in a full-window scroll container;
 * a mobile-safe replacement must not let that container become page-scrollable
 * underneath nested mobile UI, which is why iOS needed the guard it carried.
 */
export default function AppLayout() {
  return (
    <AuthGuard>
      <AuthenticatedWarmup />
      <WorkspaceProvider>
        <AppShell />
      </WorkspaceProvider>
    </AuthGuard>
  )
}
