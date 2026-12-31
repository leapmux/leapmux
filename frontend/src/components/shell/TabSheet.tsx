import type { Component, JSX } from 'solid-js'
import type { NavigationControlsProps } from './NavigationControls'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createEffect, onCleanup, Show } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { centerUnlessVisible } from '~/components/workspace/revealWorkspaceRow'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { pluralize } from '~/lib/plural'
import * as styles from './TabBar.css'

export type TabSheetNavigationProps = Pick<
  NavigationControlsProps,
  'canGoBack' | 'canGoForward' | 'onBack' | 'onForward'
>

interface TabSheetProps {
  /** Whether the sheet is open — the shell's overlay state owns this. */
  open: () => boolean
  onClose: () => void
  onArrange?: (() => void) | undefined
  /** How many tabs the header counts. */
  tabCount: () => number
  scrollerRef?: ((el: HTMLElement | undefined) => void) | undefined
  /** Optional global history Back/Forward controls rendered in the sheet header. */
  navigation?: TabSheetNavigationProps | undefined
  /** The list rows, built by the tab bar that owns the row renderers. */
  children: JSX.Element
  recovery?: JSX.Element
}

/**
 * The mobile tab sheet: a panel dropping from directly under the tab bar,
 * inside a clip window that keeps the slide from ever crossing the bar
 * itself. (The scrim is MobileLayout's: it anchors to the content region
 * below the bar, so the bar stays bright and its chip toggles the sheet.)
 *
 * The panel is always mounted (class-flipped, like the mobile drawers, so
 * the drop-down transition runs). The LIST is not: rows mount when the sheet
 * opens and unmount after the slide-out to remove keyboard stops.
 */
export const TabSheet: Component<TabSheetProps> = (props) => {
  let panelRef: HTMLDivElement | undefined
  let scroller: HTMLElement | undefined
  const attachScroller = (el: HTMLElement) => {
    scroller = el
    props.scrollerRef?.(el)
    onCleanup(() => {
      scroller = undefined
      props.scrollerRef?.(undefined)
    })
  }
  const slide = createSlidePanel({
    open: () => props.open(),
  })

  createEffect(() => {
    if (!props.open())
      return
    const trigger = document.activeElement
    queueMicrotask(() => {
      if (!props.open() || !panelRef?.isConnected)
        return
      const selected = panelRef?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
      if (selected && scroller)
        centerUnlessVisible(scroller, selected)
      const target = selected ?? panelRef
      target.focus({ preventScroll: true })
    })
    onCleanup(() => {
      if (trigger instanceof HTMLElement && trigger.isConnected && (panelRef?.contains(document.activeElement) || document.activeElement === document.body))
        trigger.focus()
    })
  })

  function trap(event: KeyboardEvent) {
    if (event.key !== 'Tab' || !panelRef)
      return
    const stops = [
      ...panelRef.querySelectorAll<HTMLElement>('button:not(:disabled),input:not(:disabled),[tabindex="0"]'),
    ]
      .filter(el => el.tabIndex >= 0 && !el.closest('[hidden],[popover]'))
    const first = stops[0]
    const last = stops.at(-1)
    if (!first || !last || (event.shiftKey
      ? document.activeElement === first
      : document.activeElement === last) || document.activeElement === panelRef) {
      event.preventDefault()
      const next = event.shiftKey ? last : first
      next?.focus()
    }
  }

  return (
    <>
      <div class={styles.sheetPanelClip}>
        <div
          ref={(el) => {
            panelRef = el
            slide.panelRef(el)
          }}
          role="dialog"
          aria-modal="true"
          aria-label="Switch tab"
          // `slide.panelRef` synchronizes both `inert` and `aria-hidden` with `props.open()`.
          class={styles.sheetPanel}
          classList={{
            [styles.sheetPanelOpen]: slide.isOpen(),
          }}
          tabIndex={-1}
          data-testid="tab-sheet"
          onTransitionEnd={slide.onTransitionEnd}
          onKeyDown={(e) => {
            if (e.defaultPrevented || e.isComposing)
              return
            trap(e)
            if (e.key === 'Escape')
              props.onClose()
          }}
        >
          <div class={styles.sheetHeader}>
            <span class={styles.sheetTitle} data-testid="tab-sheet-title">
              {pluralize(props.tabCount(), 'tab')}
            </span>
            <Show when={props.navigation}>
              {nav => (
                <div class={styles.sheetNavActions}>
                  <IconButton
                    icon={ArrowLeft}
                    iconSize="md"
                    size="md"
                    state={nav().canGoBack() ? IconButtonState.Enabled : IconButtonState.Disabled}
                    title="Go Back"
                    data-testid="tab-sheet-back"
                    onClick={() => {
                      props.onClose()
                      nav().onBack()
                    }}
                  />
                  <IconButton
                    icon={ArrowRight}
                    iconSize="md"
                    size="md"
                    state={nav().canGoForward() ? IconButtonState.Enabled : IconButtonState.Disabled}
                    title="Go Forward"
                    data-testid="tab-sheet-forward"
                    onClick={() => {
                      props.onClose()
                      nav().onForward()
                    }}
                  />
                </div>
              )}
            </Show>
            <Show when={props.onArrange}>
              {arrange => (
                <button type="button" class={styles.arrange} data-testid="tab-sheet-arrange" onClick={() => arrange()()}>
                  Arrange in Sidebar
                  <ChevronRight size={14} />
                </button>
              )}
            </Show>
          </div>
          <Show when={slide.present()}>
            <div ref={el => attachScroller(el)} class={styles.sheetContent}>
              <div class={styles.sheetList} role="tablist" data-testid="tab-sheet-list">
                {props.children}
              </div>
              {props.recovery}
            </div>
          </Show>
        </div>
      </div>
    </>
  )
}
