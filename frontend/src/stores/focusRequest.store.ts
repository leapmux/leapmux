import { createSignal } from 'solid-js'

/**
 * The place that takes the keyboard focus after the selection of a tab, instead of its content.
 *
 * `Enter` in the empty composer approves an open permission prompt once. The command palette opens
 * a prompt with `Enter`, so a second or a held `Enter` there would approve what the user only wanted
 * to read. The focus then goes to the prompt itself, which does nothing with a key. A choice that
 * opens the changed files of a tab gives the focus to that list.
 */
const [target, setTarget] = createSignal<{ tabId: string, place: 'prompt' | 'elsewhere' }>()
let promptWatch: AbortController | undefined

/** Give the focus to the prompt of an agent, now or when its tab shows the prompt. */
export function requestPromptFocus(agentId: string): void {
  promptWatch?.abort()
  setTarget({ tabId: agentId, place: 'prompt' })
}

/**
 * The prompt took the focus. The request ends when another element gets it, also when the prompt is gone
 * by then. Otherwise the next prompt of the agent would take the focus from the composer, in the middle
 * of a text. `focusin` and not `focusout` of the prompt, because WebKit gives a clicked button no focus.
 */
export function promptTookFocus(prompt: HTMLElement): void {
  promptWatch?.abort()
  promptWatch = new AbortController()
  document.addEventListener('focusin', ({ target: focused }) => {
    if (!(focused instanceof Node && prompt.contains(focused)))
      endFocusRequest()
  }, { signal: promptWatch.signal })
}

/** The caller gives the focus to a place outside the tab, such as the list of files. */
export function keepFocusElsewhere(tabId: string): void {
  promptWatch?.abort()
  setTarget({ tabId, place: 'elsewhere' })
}

/** The content of a tab may take the focus again. The user selected a tab or a workspace, or moved the focus. */
export function endFocusRequest(): void {
  promptWatch?.abort()
  setTarget(undefined)
}

/** End the request of a tab that another one replaced on the screen, such as a file that opened from the list. */
export function endFocusRequestOfOtherTab(shownTabId: string): void {
  if (target() !== undefined && target()!.tabId !== shownTabId)
    endFocusRequest()
}

/** Whether the prompt of the agent has the focus, or waits for it. A new request notifies again. Reactive. */
export function wantsPromptFocus(agentId: string | null | undefined): boolean {
  const request = target()
  return request?.place === 'prompt' && request.tabId === agentId
}

/** Whether a place outside the tab has the focus. Reactive. */
export function keepsFocusElsewhere(tabId: string): boolean {
  const request = target()
  return request?.place === 'elsewhere' && request.tabId === tabId
}

/**
 * Whether the content of a tab, its composer or its terminal, must not take the focus by itself. It can
 * mount or come on the screen long after the selection. Reactive.
 */
export function contentYieldsFocus(tabId: string): boolean {
  return target()?.tabId === tabId
}
