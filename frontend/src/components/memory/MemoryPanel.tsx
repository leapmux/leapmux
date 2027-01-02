import type { Component, JSX } from 'solid-js'
import { onMount, Show } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import * as styles from './memory.css'

interface MemoryPanelProps {
  'inline': boolean
  'title': string
  'class': string
  'busy'?: boolean
  'onClose': () => void | boolean
  'data-testid': string
  'children': JSX.Element
}

/** Keep the same fields and actions in the Memory tab and the standalone dialog. */
export const MemoryPanel: Component<MemoryPanelProps> = props => (
  <Show
    when={props.inline}
    fallback={(
      <Dialog title={props.title} class={props.class} busy={Boolean(props.busy)} onClose={props.onClose} data-testid={props['data-testid']}>
        {props.children}
      </Dialog>
    )}
  >
    <section
      ref={el => onMount(() => el.focus())}
      tabIndex={-1}
      aria-label={props.title}
      class={styles.panel}
      data-testid={props['data-testid']}
      onKeyDown={(e) => {
        if (e.key !== 'Escape' || e.isComposing || e.defaultPrevented || e.target.closest('[popover]') || hasOpenMenuPopover())
          return
        e.preventDefault()
        e.stopPropagation()
        if (!props.busy)
          props.onClose()
      }}
    >
      <h3 class={styles.headingName}>{props.title}</h3>
      {props.children}
    </section>
  </Show>
)
