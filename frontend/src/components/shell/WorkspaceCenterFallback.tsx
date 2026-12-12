import type { Component } from 'solid-js'
import type { LayoutRetry } from './useWorkspaceCreation'
import Plus from 'lucide-solid/icons/plus'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { StartupErrorBody } from '~/components/common/StartupPanel'
import { ThemeChooser } from '~/components/common/ThemeChooser'
import { useThemeChooser } from '~/components/common/useThemeChooser'
import { getShortcutHintsText } from '~/lib/shortcuts/display'
import { themeStore } from '~/lib/themeStore'
import * as styles from './AppShell.css'

interface WorkspaceCenterFallbackProps {
  /** True when no workspace is selected. */
  noWorkspace: boolean
  /** The watchdog fired and the bootstrap still has not delivered a workspace. */
  bootstrapTimedOut: boolean
  layoutRetry?: LayoutRetry | undefined
  onNewWorkspace: () => void
}

/**
 * Both layouts show the same welcome state and bootstrap failures. Only
 * this window has the receipt for a creation it just confirmed.
 */
export const WorkspaceCenterFallback: Component<WorkspaceCenterFallbackProps> = (props) => {
  const themeBinding = useThemeChooser()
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
                  error={props.layoutRetry
                    ? 'The workspace\'s state never arrived. Check your connection to the Hub, then retry or reload.'
                    : 'The workspace\'s state never arrived. Check your connection to the Hub, then reload.'}
                />
                <button class="outline" onClick={() => window.location.reload()}>
                  <span class={styles.emptyTileActionContent}><span>Reload</span></span>
                </button>
              </div>
            </Show>
            <Show when={props.layoutRetry}>
              {retry => (
                <>
                  <Show when={!props.bootstrapTimedOut}><span role="status">Workspace created. Waiting for its layout.</span></Show>
                  <Show when={retry().error()}>{message => <span role="alert">{message()}</span>}</Show>
                  <button class="outline" disabled={retry().busy()} onClick={() => void retry().run()}>Retry load</button>
                </>
              )}
            </Show>
          </div>
        </Show>
      )}
    >
      <div class={styles.emptyTileActions} data-testid="no-workspace-empty-state">
        <button
          class="outline"
          data-testid="create-workspace-button"
          onClick={() => props.onNewWorkspace()}
        >
          <Icon icon={Plus} size="sm" />
          <span class={styles.emptyTileActionContent}>
            <span>Create a new workspace...</span>
            <Show when={getShortcutHintsText('app.newWorkspaceDialog')}>
              {shortcut => <span class={styles.emptyTileActionShortcut}>{shortcut()}</span>}
            </Show>
          </span>
        </button>
        {/*
          A user with no workspace yet is looking at their first screen of the
          app, so the theme is offered here as well as in Preferences. Not
          restricted to solo mode: this fallback is mode-agnostic by design, and a
          hub or web user's first impression is the same screen.
        */}
        <ThemeChooser value={themeBinding.value()} onChange={themeBinding.onChange} align="center" systemMode={themeStore.systemMode()} />
      </div>
    </Show>
  )
}
