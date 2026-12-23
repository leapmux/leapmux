import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { LayoutRetry } from './useWorkspaceCreation'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import { createMemo, Show } from 'solid-js'
import { StartupErrorBody } from '~/components/common/StartupPanel'
import * as styles from './AppShell.css'
import { TabLauncher } from './TabLauncher'

interface WorkspaceCenterFallbackProps {
  /** True when no workspace is selected. */
  noWorkspace: boolean
  /** The watchdog fired and the bootstrap still has not delivered a workspace. */
  bootstrapTimedOut: boolean
  layoutRetry?: LayoutRetry | undefined
  launcher: Launcher
  view: TabView
  repoGitStore: ReturnType<typeof createRepoGitStore>
  activity: (id: string) => AgentActivityState | undefined
}

/**
 * Both layouts show the same welcome launcher and bootstrap failures. Only
 * this window has the receipt for a creation it just confirmed.
 */
export const WorkspaceCenterFallback: Component<WorkspaceCenterFallbackProps> = (props) => {
  const welcomeDraft = createMemo(() => (props.noWorkspace
    ? props.launcher.welcomeDraft()
    : undefined))
  return (
    <Show
      when={props.noWorkspace}
      fallback={(
        <Show when={props.layoutRetry || props.bootstrapTimedOut}>
          <div class={styles.emptyTileActions}>
            <Show when={props.bootstrapTimedOut}>
              <div data-testid="workspace-bootstrap-failed">
                <StartupErrorBody
                  title="Couldn't load this workspace"
                  error="The workspace's state never arrived. Check your connection to the Hub, then retry or reload."
                />
                <button type="button" class="outline" onClick={() => window.location.reload()}>
                  <span class={styles.emptyTileActionContent}><span>Reload</span></span>
                </button>
              </div>
            </Show>
            <Show when={props.layoutRetry}>
              {retry => (
                <>
                  <Show when={!props.bootstrapTimedOut}><span role="status">Workspace created. Waiting for its layout.</span></Show>
                  <Show when={retry().error()}>{message => <span role="alert">{message()}</span>}</Show>
                  <button type="button" class="outline" disabled={retry().busy()} onClick={() => void retry().run()}>Retry Load</button>
                </>
              )}
            </Show>
          </div>
        </Show>
      )}
    >
      <div class={styles.noWorkspaceLauncher} data-testid="no-workspace-empty-state">
        <Show when={welcomeDraft()} keyed>
          {draft => (
            <TabLauncher
              draft={draft}
              launcher={props.launcher}
              view={props.view}
              repoGitStore={props.repoGitStore}
              activity={props.activity}
            />
          )}
        </Show>
      </div>
    </Show>
  )
}
