import type { Component } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import Minimize2 from 'lucide-solid/icons/minimize-2'
import { createEffect, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { usePreferences } from '~/context/PreferencesContext'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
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
 * Uses the same slide animation, first-slide arming, `inert` handling, and
 * top-right Exit full view control as `QuakeTerminalPanel` while keeping the
 * titlebar, sidebars, and mobile top tab bar visible and interactive.
 */
export const LauncherFullViewOverlay: Component<LauncherFullViewOverlayProps> = (props) => {
  const preferences = usePreferences()
  const activeDraft = () => props.launcher.expandedDraft()
  const [renderedDraft, setRenderedDraft] = createSignal<DraftTab | undefined>(undefined)
  const [firstSlideArmed, setFirstSlideArmed] = createSignal(false)

  const open = () => firstSlideArmed() && activeDraft() !== undefined

  createEffect(() => {
    const current = activeDraft()
    if (current) {
      setRenderedDraft(current)
      return
    }
    if (!renderedDraft())
      return
    const durationMs = prefersReducedMotion()
      ? 0
      : preferences.quakeAnimationMs()
    if (durationMs <= 0) {
      setRenderedDraft(undefined)
      return
    }
    const timer = window.setTimeout(() => {
      if (!activeDraft())
        setRenderedDraft(undefined)
    }, durationMs + 40)
    onCleanup(() => clearTimeout(timer))
  })

  const armFirstSlide = (el: HTMLDivElement) => {
    onMount(() => {
      void el.offsetHeight
      setFirstSlideArmed(true)
    })
    onCleanup(() => setFirstSlideArmed(false))
    createEffect(() => {
      if (open())
        el.removeAttribute('inert')
      else
        el.setAttribute('inert', '')
    })
  }

  return (
    <Show when={renderedDraft()}>
      {shown => (
        <div
          class={styles.overlayClip}
          style={{
            '--launcher-overlay-duration': `${preferences.quakeAnimationMs()}ms`,
          }}
        >
          <div
            ref={armFirstSlide}
            class={styles.overlayPanel}
            data-testid="launcher-full-view"
            data-launcher-overlay-open={open()
              ? 'true'
              : 'false'}
            aria-hidden={open()
              ? undefined
              : 'true'}
            onTransitionEnd={(event) => {
              if (event.target === event.currentTarget && event.propertyName === 'transform' && !activeDraft())
                setRenderedDraft(undefined)
            }}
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
