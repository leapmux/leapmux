import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import Minimize2 from 'lucide-solid/icons/minimize-2'
import { createRenderEffect, createSignal, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import * as styles from './LauncherFullViewOverlay.css'
import { TabLauncher } from './TabLauncher'

export interface LauncherFullViewOverlayProps {
  launcher: Launcher
  view: TabView
  repoGitStore: ReturnType<typeof createRepoGitStore>
  activity: (id: string) => AgentActivityState | undefined
}

/**
 * Center-area Full view for `TabLauncher`, mounted beside `QuakeTerminalPanel`
 * inside `DesktopLayout`'s center column and `MobileLayout`'s content band.
 *
 * Uses the shared slide-down/up lifecycle, first-slide arming, `inert` handling,
 * and top-right Exit full view control while keeping the titlebar, sidebars,
 * and mobile top tab bar visible and interactive.
 */
export const LauncherFullViewOverlay: Component<LauncherFullViewOverlayProps> = (props) => {
  const activeDraft = () => props.launcher.expandedDraft()
  const [latchedDraft, setLatchedDraft] = createSignal<DraftTab | undefined>(untrack(activeDraft))
  const slide = createSlidePanel({
    open: () => activeDraft() !== undefined,
  })

  createRenderEffect(() => {
    const current = activeDraft()
    if (current)
      setLatchedDraft(current)
    else if (!slide.present())
      setLatchedDraft(undefined)
  })

  const renderedDraft = () => (slide.present()
    ? activeDraft() ?? latchedDraft()
    : undefined)

  return (
    <Show when={renderedDraft()}>
      {shown => (
        <div class={styles.overlayClip}>
          <div
            ref={slide.panelRef}
            class={styles.overlayPanel}
            data-testid="launcher-full-view"
            data-launcher-overlay-open={slide.isOpen()
              ? 'true'
              : 'false'}
            aria-hidden={activeDraft() !== undefined
              ? undefined
              : 'true'}
            onTransitionEnd={slide.onTransitionEnd}
          >
            <button
              type="button"
              class={styles.overlayClose}
              data-testid="launcher-full-view-close"
              onClick={() => props.launcher.collapse(shown().id)}
            >
              <Icon icon={Minimize2} size="xs" />
              <span>Exit full view</span>
            </button>
            <div class={styles.overlayBody}>
              <Show when={shown()} keyed>
                {draft => (
                  <TabLauncher
                    draft={draft}
                    launcher={props.launcher}
                    view={props.view}
                    repoGitStore={props.repoGitStore}
                    activity={props.activity}
                    fullView
                    closing={!activeDraft()}
                  />
                )}
              </Show>
            </div>
          </div>
        </div>
      )}
    </Show>
  )
}
