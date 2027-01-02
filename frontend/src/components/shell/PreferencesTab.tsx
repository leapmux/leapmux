import type { ParentProps } from 'solid-js'
import type { CommandTerminals } from '~/context/CommandTerminalContext'
import Columns2 from 'lucide-solid/icons/columns-2'
import Maximize from 'lucide-solid/icons/maximize'
import Settings from 'lucide-solid/icons/settings'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, onCleanup, onMount, Show, useContext } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { useViewportBelow } from '~/hooks/useViewportBelow'
import { hasOpenMenuPopover, OPEN_DIALOG_SELECTOR } from '~/lib/textInputBehavior'
import * as styles from './PreferencesTab.css'
import * as tabs from './TabBar.css'

/** The router owns the section. Only the window knows where its settings tab is displayed. */
const [host, setHost] = createSignal<HTMLElement>()
export const preferencesHost = host
const [commandTerminals, setCommandTerminals] = createSignal<CommandTerminals>()
/** Command terminals from the shell that owns PreferencesSlot, bridged across the Portal boundary. */
export const preferencesCommandTerminals = commandTerminals
const [coversWorkspace, setCoversWorkspace] = createSignal(false)
export const preferencesCoverWorkspace = coversWorkspace

export function PreferencesSlot() {
  let slot!: HTMLDivElement
  const terminals = useContext(CommandTerminalContext)
  onMount(() => {
    setHost(slot)
    setCommandTerminals(terminals)
  })
  onCleanup(() => {
    setHost(current => current === slot ? undefined : current)
    setCommandTerminals(current => current === terminals ? undefined : current)
  })
  return <div ref={slot} class={styles.slot} />
}

export function PreferencesTab(props: ParentProps<{ onClose: () => void }>) {
  // Reserve 640 pixels for settings and at least 360 for the workspace.
  const narrow = useViewportBelow(1000)
  const [expanded, setExpanded] = createSignal(false)
  const full = () => narrow() || expanded()
  let root!: HTMLElement
  createEffect(() => setCoversWorkspace(full()))
  onCleanup(() => setCoversWorkspace(false))
  onMount(() => {
    // Saving a setting can disable or remove the focused button. The browser then sends Escape to the body.
    const onEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing)
        return
      if (event.target !== document.body && !(event.target instanceof Node && root.contains(event.target)))
        return
      if (hasOpenMenuPopover() || document.querySelector(OPEN_DIALOG_SELECTOR))
        return
      event.preventDefault()
      props.onClose()
    }
    window.addEventListener('keydown', onEscape)
    onCleanup(() => window.removeEventListener('keydown', onEscape))
    const origin = document.activeElement
    root.focus({ preventScroll: true })
    onCleanup(() => {
      if (origin instanceof HTMLElement && origin.isConnected && (root.contains(document.activeElement) || document.activeElement === document.body))
        origin.focus({ preventScroll: true })
    })
  })
  return (
    <section
      ref={root}
      data-testid="preferences-tab"
      data-command-page
      aria-label="Preferences"
      tabIndex={-1}
      class={styles.pane}
      classList={{ [styles.expanded]: full() }}
    >
      <header class={tabs.tabBar} style={{ 'align-items': 'center' }}>
        <div role="tablist" class={tabs.tabList} aria-label="Window">
          <button type="button" role="tab" id="preferences-title" aria-controls="preferences-body" aria-selected="true" data-selected="true" class={tabs.tab} onClick={() => root.focus()}>
            <Icon icon={Settings} size="sm" />
            {' '}
            Preferences
          </button>
        </div>
        <Show when={!narrow()}>
          <IconButton icon={expanded() ? Columns2 : Maximize} size="sm" title={expanded() ? 'Show Beside Workspace' : 'Maximize Preferences'} onClick={() => setExpanded(value => !value)} />
        </Show>
        <IconButton icon={X} size="sm" aria-label="Close" onClick={() => props.onClose()} />
      </header>
      <div role="tabpanel" aria-labelledby="preferences-title" id="preferences-body" class={styles.body}>
        {props.children}
      </div>
    </section>
  )
}
