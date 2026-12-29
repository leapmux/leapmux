import type { Accessor } from 'solid-js'
import type { TabDetails } from '~/stores/tab.helpers'
import type { Tab } from '~/stores/tab.types'
import { onCleanup, untrack, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'
import { isEmbeddedRowControl } from '~/lib/tabDoubleTap'
import { isAgentTab } from '~/stores/tab.types'

export interface AgentTabTarget {
  anchor: HTMLElement
  tab: Accessor<Tab>
  details: Accessor<TabDetails>
  layout: 'strip' | 'sheet' | 'sidebar'
  disabled: Accessor<boolean>
}

interface AgentTabHover {
  enter: (target: AgentTabTarget) => void
  leave: (target: AgentTabTarget) => void
  cancel: (target: AgentTabTarget) => void
}

export const AgentTabHoverContext = createStableContext<AgentTabHover>('shell/AgentTabHover')

/** Rows are keyed by tab type and ID. Keep the tab and its details live across updates. */
export function useAgentTabHover(
  tab: Accessor<Tab>,
  details: Accessor<TabDetails>,
  layout: AgentTabTarget['layout'],
  disabled: Accessor<boolean>,
) {
  const host = useContext(AgentTabHoverContext)
  if (!host || !isAgentTab(untrack(tab)))
    return undefined

  return (anchor: HTMLElement) => {
    const target = { anchor, tab, details, layout, disabled }
    const over = (event: PointerEvent) => {
      if (event.pointerType === 'touch' || event.buttons || disabled()) {
        host.cancel(target)
        return
      }
      // The pointer may cross a row action on its way to the card.
      const detail = event.target instanceof Element && event.target.closest('[data-tab-hover-detail]')
      if (isEmbeddedRowControl(event.target) || detail)
        host.leave(target)
      else
        host.enter(target)
    }
    const leave = () => host.leave(target)
    anchor.addEventListener('pointerover', over)
    anchor.addEventListener('pointerleave', leave)
    onCleanup(() => {
      anchor.removeEventListener('pointerover', over)
      anchor.removeEventListener('pointerleave', leave)
      host.cancel(target)
    })
  }
}
