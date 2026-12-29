import type { ParentComponent } from 'solid-js'
import type { AgentTabTarget } from './agentTabHover'
import type { AgentSessionInfo } from '~/stores/agentSession.store'
import type { RepoGitStore } from '~/stores/repoGit'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { useAgentInfoCard } from '~/components/chat/AgentInfoCard'
import * as styles from '~/components/chat/ChatView.css'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { readViewportRect } from '~/lib/popoverPosition'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { repoGitView } from '~/stores/repoGit'
import { agentTabToInfo } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { AgentTabHoverContext } from './agentTabHover'

interface AgentTabInfoSource {
  repoGitStore: RepoGitStore
  sessionInfo: (id: string) => AgentSessionInfo
}

/** Load session details and start the card's countdown only after the hover delay. */
function AgentTabInfo(props: AgentTabInfoSource & { target: AgentTabTarget }) {
  const tab = () => props.target.tab()
  const details = () => props.target.details()
  const git = createMemo(() => repoGitView(tab(), props.repoGitStore, tab()))
  const info = useAgentInfoCard({
    get agent() { return agentTabToInfo(tab()) },
    get agentSessionInfo() { return props.sessionInfo(tab().id) },
    get tabDetails() { return details() },
    get branchName() { return git().branchLabel },
    get gitView() { return git() },
    get homeDir() { return workerInfoStore.getHomeDir(tab().workerId ?? '') },
    get workerName() { return workerInfoStore.getName(tab().workerId ?? '') },
  })
  return (
    <div class={styles.infoRows}>
      <strong class={styles.infoTabTitle}>{details().title}</strong>
      <Show when={details().metadata}>
        {metadata => <span class={styles.infoLabel}>{metadata()}</span>}
      </Show>
      {info.infoHoverCardContent()}
    </div>
  )
}

/** One card serves the strip, the sheet, and every workspace in the sidebar. */
export const AgentTabHoverProvider: ParentComponent<AgentTabInfoSource> = (props) => {
  const [current, setCurrent] = createSignal<AgentTabTarget>()
  const [shown, setShown] = createSignal(false)
  const timers = createOwnedTimers()
  let card: HTMLElement | undefined

  const dismiss = () => {
    timers.clear()
    setShown(false)
    setCurrent(undefined)
  }

  const enter = (target: AgentTabTarget) => {
    if (current() === target) {
      // Crossing from icon to title must neither restart the delay nor close the card.
      if (shown())
        timers.clear()
      return
    }
    dismiss()
    setCurrent(target)
    timers.after(SHOW_DELAY_MS, () => {
      if (!target.anchor.isConnected || target.anchor.closest('[inert]') || hasOpenMenuPopover())
        dismiss()
      else
        setShown(true)
    })
  }

  const leave = (target: AgentTabTarget) => {
    if (current() !== target)
      return
    if (shown()) {
      timers.clear()
      timers.after(HIDE_DELAY_MS, dismiss)
    }
    else {
      dismiss()
    }
  }

  const cancel = (target: AgentTabTarget) => {
    if (current() === target)
      dismiss()
  }

  // Listen only while a pointer is waiting for the card or reading it.
  createEffect(() => {
    const target = current()
    if (!target)
      return
    if (target.disabled()) {
      dismiss()
      return
    }
    const controller = new AbortController()
    const options = { capture: true, signal: controller.signal }
    document.addEventListener('pointerdown', (event) => {
      if (!(event.target instanceof Node && card?.contains(event.target)))
        dismiss()
    }, options)
    document.addEventListener('keydown', (event) => {
      if (event.key !== 'Escape')
        return
      if (shown()) {
        event.preventDefault()
        event.stopPropagation()
      }
      dismiss()
    }, options)
    document.addEventListener('scroll', (event) => {
      if (event.target instanceof Node && event.target.contains(target.anchor))
        dismiss()
    }, options)
    // Capturing blur here would close the card when a copy button takes focus.
    window.addEventListener('blur', dismiss, { signal: controller.signal })
    onCleanup(() => controller.abort())
  })

  return (
    <AgentTabHoverContext.Provider value={{ enter, leave, cancel }}>
      {props.children}
      <Show when={shown() && current()} keyed>
        {(target) => {
          const anchor = () => {
            const rect = target.anchor.getBoundingClientRect()
            // Keep other sidebar rows reachable while the card is open.
            if (target.layout !== 'sidebar' || !card)
              return rect
            const viewport = readViewportRect()
            const width = card.offsetWidth
            // Align the top edges when opening down and the bottom edges when opening up.
            if (rect.right + width <= viewport.right)
              return { left: rect.right, right: rect.right + width, top: rect.bottom, bottom: rect.top }
            if (rect.left - width >= viewport.left)
              return { left: rect.left - width, right: rect.left, top: rect.bottom, bottom: rect.top }
            return rect
          }
          const keepOpen = () => timers.clear()
          const scheduleClose = () => leave(target)
          onCleanup(() => {
            card?.removeEventListener('pointerenter', keepOpen)
            card?.removeEventListener('pointerleave', scheduleClose)
            card = undefined
          })
          return (
            <DropdownMenu
              as="card"
              class={styles.infoTabCard}
              data-testid="agent-tab-info"
              aria-label="Agent Info"
              open={() => true}
              anchorRef={anchor}
              popoverRef={(el) => {
                card = el
                el.addEventListener('pointerenter', keepOpen)
                el.addEventListener('pointerleave', scheduleClose)
              }}
              onToggle={(open) => {
                if (!open)
                  cancel(target)
              }}
            >
              <AgentTabInfo target={target} repoGitStore={props.repoGitStore} sessionInfo={props.sessionInfo} />
            </DropdownMenu>
          )
        }}
      </Show>
    </AgentTabHoverContext.Provider>
  )
}
