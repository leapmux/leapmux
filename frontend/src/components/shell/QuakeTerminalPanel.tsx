import type { Component } from 'solid-js'
import type { QuakeKey, QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { TerminalTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { X } from 'lucide-solid'
import { createEffect, createMemo, createSignal, on, onCleanup, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { focusedTerminalId, TerminalView } from '~/components/terminal/TerminalView'
import { usePreferences } from '~/context/PreferencesContext'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { TERMINAL_KEY_BAR_HIDE_SELECTOR, TERMINAL_KEY_BAR_SELECTOR } from '~/lib/terminalKeyBar'
import * as styles from './QuakeTerminalPanel.css'

export interface QuakeTerminalPanelProps {
  quakeStore: QuakeTerminalStore
  view: TabView
  metadata: TabMetadataStore
  /**
   * The quake key of the FOCUSED tab, or null when it has none.
   *
   * A key, not a tab id, because the panel belongs to a working directory: two
   * tabs in one directory show the same panel, and switching between them must
   * not swap the shell underneath. Null only when the focused tab has no worker
   * or no working directory -- every tab TYPE has a panel, agent or not.
   */
  activeQuakeKeyId: () => string | null
  /** Hide the panel of one directory. Wired to the store's `close`. */
  onClose: (key: QuakeKey) => void
  onInput: (terminalId: string, data: Uint8Array) => void
  onResize: (terminalId: string, cols: number, rows: number) => Promise<void>
  onContentReady: (terminalId: string) => void
  /** Whether a tab rename is open anywhere; see TerminalViewProps.tabEditing. */
  tabEditing?: () => boolean
  /** See TerminalViewProps.isWorkerStreamOnline. */
  isWorkerStreamOnline: (workerId: string) => boolean
  /** See TerminalViewProps.presenceActive. */
  presenceActive?: boolean
  /** See TerminalViewProps.presenceEpoch. */
  presenceEpoch?: number
  /** See TerminalViewProps.workspaceArchived. */
  workspaceArchived?: boolean | undefined
}

/**
 * The quake terminal: a shell that slides over the centre area for one working
 * DIRECTORY.
 *
 * Nothing renders until the first open, which is what makes the feature lazy --
 * a user who never presses the shortcut pays no xterm, no RPC and no watch
 * entry. Once a panel exists it stays MOUNTED while closed, and only its
 * transform changes: unmounting would trip `TerminalView`'s cleanup dispose and
 * throw away the WebGL slot and the live buffer on every toggle, which is the
 * opposite of what a quake terminal is for.
 *
 * Every live quake terminal goes to one `TerminalView`, and only the focused
 * directory's is visible. That is what makes switching tabs instant: each
 * terminal keeps its own xterm and scrollback, and `TerminalView` hides the rest
 * with `visibility: hidden` so their dimensions stay valid. Only the visible one
 * competes for a WebGL context. Switching between two tabs of the SAME
 * directory changes nothing here at all -- they resolve to one key, so the same
 * shell stays on screen mid-keystroke.
 */
export const QuakeTerminalPanel: Component<QuakeTerminalPanelProps> = (props) => {
  const preferences = usePreferences()

  const entry = createMemo(() => {
    const keyId = props.activeQuakeKeyId()
    return keyId === null
      ? undefined
      : props.quakeStore.entryFor(keyId)
  })

  /**
   * Every quake terminal this client holds, as terminal tabs.
   *
   * Read from the view's own memo rather than mapped back through
   * `getTerminalTab` here: the view already assembles this exact list, and a
   * second reconstruction per render is one more place a field can be served
   * differently.
   */
  const terminals = (): TerminalTab[] => props.view.detachedTerminalTabs()

  const isEntryOpen = () => entry()?.open === true
  const slide = createSlidePanel({
    open: isEntryOpen,
    // Mounting is owned by `anyPanel()` so background xterm buffers stay alive.
    animateExit: () => false,
  })
  const open = () => slide.isOpen()
  const [focusRequested, setFocusRequested] = createSignal(false)
  let terminalBody: HTMLDivElement | undefined

  const attachPanel = (el: HTMLDivElement) => {
    slide.panelRef(el)
    createEffect(on(open, (isOpen) => {
      setFocusRequested(isOpen)
      if (!isOpen)
        return

      // The terminal may mount after the Worker answers. An outside click
      // cancels the request even if the element it hits already has focus.
      const document = el.ownerDocument
      const isInTerminal = (target: EventTarget | null) => target instanceof Node && terminalBody?.contains(target) === true
      const isInKeyBarAction = (target: EventTarget | null) => {
        if (!(target instanceof Node))
          return false
        const targetEl = target instanceof Element
          ? target
          : target.parentElement
        if (
          targetEl?.closest(TERMINAL_KEY_BAR_SELECTOR) == null
          || targetEl.closest(TERMINAL_KEY_BAR_HIDE_SELECTOR) != null
        ) {
          return false
        }
        const focused = focusedTerminalId()
        const quakeTerminalId = entry()?.terminalId
        return focused === undefined || focused === quakeTerminalId
      }
      const onPointerDown = (event: PointerEvent) => {
        if (isInTerminal(event.target)) {
          setFocusRequested(true)
          return
        }
        if (isInKeyBarAction(event.target))
          return
        setFocusRequested(false)
      }
      const onFocusIn = (event: FocusEvent) => {
        if (!isInTerminal(event.target) && !isInKeyBarAction(event.target))
          setFocusRequested(false)
      }
      document.addEventListener('pointerdown', onPointerDown, true)
      document.addEventListener('focusin', onFocusIn, true)
      onCleanup(() => {
        document.removeEventListener('pointerdown', onPointerDown, true)
        document.removeEventListener('focusin', onFocusIn, true)
      })
    }))
  }

  // The panel exists as soon as ANY directory has one, not just the focused
  // one: a background directory's shell must keep receiving bytes, and its
  // xterm has to stay mounted for that.
  const anyPanel = () => props.quakeStore.detachedTerminals().length > 0 || entry() !== undefined

  return (
    <Show when={anyPanel()}>
      <div
        class={styles.quakeClip}
        style={{
          // One property drives ONE axis: the PANEL's orientation rule picks
          // whether it lands on height or width, so there is no second value to
          // keep in step. It rides on the clip because the clip is the box that
          // percentage resolves against -- the centre area -- and the panel
          // inherits it from here.
          '--quake-size': `${preferences.quakeSizePercent()}%`,
          '--quake-duration': `${preferences.quakeAnimationMs()}ms`,
        }}
      >
        <div
          ref={attachPanel}
          class={styles.quakePanel}
          data-testid="quake-panel"
          // DOM marker identifying the Quake panel container.
          data-quake-panel
          data-quake-orientation={preferences.quakeOrientation()}
          data-quake-open={open()
            ? 'true'
            : 'false'}
          // `attachPanel` forwards to `slide.panelRef`, which synchronizes
          // `inert` and `aria-hidden` with `isEntryOpen()` so closed panels
          // stay out of the tab order and accessibility tree.
        >
          {/* The one pointer route to hide the panel.
              A keyboard user has the toggle chord, but the panel covers the
              whole centre area and a touch device has no chord at all -- a
              panel the Control CLI opened on a phone was otherwise impossible
              to dismiss without a page reload. */}
          <Show when={entry()}>
            {shown => (
              <IconButton
                class={styles.quakeClose}
                icon={X}
                iconSize="xs"
                title="Hide the Quake Terminal"
                aria-label="Hide the Quake Terminal"
                onClick={() => props.onClose(shown())}
              />
            )}
          </Show>
          <div ref={terminalBody} class={styles.quakeBody}>
            <TerminalView
              terminals={terminals()}
              isWorkerStreamOnline={props.isWorkerStreamOnline}
              activeTerminalId={entry()?.terminalId || null}
              visible={open()}
              tileFocused={open() && focusRequested()}
              {...(props.tabEditing !== undefined
                ? { tabEditing: props.tabEditing }
                : {})}
              getLastOffset={id => props.metadata.get(id)?.lastOffset}
              onInput={props.onInput}
              onResize={props.onResize}
              onContentReady={props.onContentReady}
              presenceActive={props.presenceActive ?? true}
              presenceEpoch={props.presenceEpoch ?? 0}
              workspaceArchived={props.workspaceArchived}
            />
          </div>
        </div>
      </div>
    </Show>
  )
}
