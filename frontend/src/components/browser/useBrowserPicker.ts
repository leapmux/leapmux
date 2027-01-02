import type { Accessor } from 'solid-js'
import type { BrowserAgentDirectory } from './BrowserBindMenu'
import type { PickSend } from './PickPopover'
import type { BrowserPick, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { SendAgentInputResult } from '~/lib/sendAgentInput'
import { createEffect, createSignal, onCleanup, onMount } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { randomUUID } from '~/lib/idGenerator'
import { createPickerActivation } from '~/lib/pickerActivation'
import { sendAgentInput } from '~/lib/sendAgentInput'
import { formatPickMessage, pickAttachments } from './browserPick'

/** A pick that the popover shows, and the page that it was made on. */
export interface OpenPick {
  pick: BrowserPick
  /** The page's URL when the pick arrived; a different one is a navigation. */
  pageUrl: string
}

export interface UseBrowserPickerOptions {
  workerId: Accessor<string>
  tabId: Accessor<string>
  onScreen: Accessor<boolean>
  documentVisible: Accessor<boolean>
  archived: Accessor<boolean>
  state: Accessor<BrowserState | undefined>
  boundAgentId: Accessor<string>
  agents: Accessor<BrowserAgentDirectory>
  onShowAgent: (agentId: string) => void
  root: () => HTMLDivElement | undefined
}

export interface BrowserPickerController {
  pickerActivationId: Accessor<string>
  pickerActive: Accessor<boolean>
  pickerEnabled: Accessor<boolean>
  togglePicker: () => void
  openPick: Accessor<OpenPick | undefined>
  showPick: (pick: BrowserPick) => void
  dismissPick: () => void
  sendOpenPick: (pick: BrowserPick, send: PickSend) => Promise<void>
}

/**
 * Owns a Browser pane's element picker lifecycle (`SetBrowserPicker`),
 * capture-phase Escape cancellation, and pick popover state + delivery
 * (`sendAgentInput`).
 */
export function useBrowserPicker(opts: UseBrowserPickerOptions): BrowserPickerController {
  const [openPick, setOpenPick] = createSignal<OpenPick>()

  // The input id of the last send of the open pick, kept while its note and
  // its agent stay the same; see `SendPickRequest.inputId`. Stores only the
  // pick id (never the BrowserPick message) and clears whenever the open pick
  // changes or closes so cropPng bytes are never retained across dismissals.
  let sendAttempt: { pickId: string, agentId: string, note: string, inputId: string } | undefined

  const pickerActivationId = () => opts.state()?.pickerActivationId ?? ''
  // Not disabled while a call is on its way: a focused button that turns
  // disabled hands the focus to the document, and the Esc that should cancel
  // the picker then never reaches the pane. `createPickerActivation` keeps a
  // request that arrives meanwhile.
  const pickerEnabled = () => !opts.archived()
    && opts.workerId() !== ''
    && opts.state()?.status === BrowserSessionStatus.READY

  const picker = createPickerActivation({
    workerId: opts.workerId,
    tabId: opts.tabId,
    onScreen: opts.onScreen,
    reportedActivationId: pickerActivationId,
    canStart: pickerEnabled,
    setPicker: ({ workerId, ...request }) => workerBrowser.setBrowserPicker(workerId, request),
    onError: (starting, err) => showWarnToast(starting ? 'Cannot start selecting an element' : 'Cannot stop selecting an element', err),
  })

  // Esc stops the picker while focus is anywhere in the pane. A menu or a
  // dialog inside the pane closes itself on Esc first, one layer per press.
  // Capture, because the page's keyboard sink would send the key to the page.
  let swallowedEscape = false
  const resetSwallowedEscape = () => {
    swallowedEscape = false
  }
  const onKeyDownCapture = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || e.isComposing || !picker.active())
      return
    if (e.target instanceof Element && e.target.closest('[popover], dialog'))
      return
    e.preventDefault()
    e.stopPropagation()
    swallowedEscape = true
    picker.stop()
  }
  // The release of that Esc goes nowhere either: the page never saw its press.
  const onKeyUpCapture = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || !swallowedEscape)
      return
    swallowedEscape = false
    e.stopPropagation()
  }

  createEffect(() => {
    if (!opts.onScreen() || !opts.documentVisible())
      swallowedEscape = false
  })

  onMount(() => {
    const el = opts.root()
    if (!el)
      return
    const onFocusOut = (e: FocusEvent) => {
      if (!el.contains(e.relatedTarget as Node | null))
        swallowedEscape = false
    }
    el.addEventListener('keydown', onKeyDownCapture, true)
    el.addEventListener('keyup', onKeyUpCapture, true)
    el.addEventListener('focusout', onFocusOut)
    window.addEventListener('blur', resetSwallowedEscape)
    onCleanup(() => {
      swallowedEscape = false
      el.removeEventListener('keydown', onKeyDownCapture, true)
      el.removeEventListener('keyup', onKeyUpCapture, true)
      el.removeEventListener('focusout', onFocusOut)
      window.removeEventListener('blur', resetSwallowedEscape)
    })
  })

  // A navigation of the pick's page ends the pick: its ref is gone. A page
  // that loads again after it settled navigated too, as a reload does. Each
  // pick watches its page from its own arrival.
  let pickPageSettled = false

  /** A pick from the stream: it replaces any pick that the popover shows. */
  const showPick = (pick: BrowserPick) => {
    const page = opts.state()?.pages.find(candidate => candidate.pageId === pick.pageId)
    pickPageSettled = false
    sendAttempt = undefined
    setOpenPick({ pick, pageUrl: page?.url ?? pick.url })
  }

  const dismissPick = () => {
    sendAttempt = undefined
    setOpenPick(undefined)
  }

  onCleanup(() => {
    sendAttempt = undefined
  })

  createEffect(() => {
    const open = openPick()
    if (!open) {
      pickPageSettled = false
      sendAttempt = undefined
      return
    }
    if (sendAttempt && sendAttempt.pickId !== open.pick.pickId)
      sendAttempt = undefined
    const currentState = opts.state()
    const page = currentState?.pages.find(candidate => candidate.pageId === open.pick.pageId)
    if (!page || currentState?.activePageId !== open.pick.pageId || page.url !== open.pageUrl || (page.loading && pickPageSettled)) {
      sendAttempt = undefined
      setOpenPick(undefined)
      return
    }
    if (!page.loading)
      pickPageSettled = true
  })

  /**
   * Send the open pick: bind the tab to the chosen agent, then put the pick
   * in that agent's input queue. Rejects when the pick did not reach the
   * queue, and the popover stays open for another try.
   */
  const sendOpenPick = async (pick: BrowserPick, send: PickSend): Promise<void> => {
    let result: SendAgentInputResult
    try {
      const agent = opts.agents().agents().find(candidate => candidate.id === send.agentId)
      if (!agent)
        throw new Error('That agent can no longer receive a pick.')
      const workerId = opts.workerId()
      const tabId = opts.tabId()
      if (opts.boundAgentId() !== send.agentId)
        await workerBrowser.bindBrowserTab(workerId, { tabId, agentId: send.agentId })
      if (sendAttempt?.pickId !== pick.pickId || sendAttempt.agentId !== send.agentId || sendAttempt.note !== send.note) {
        sendAttempt = {
          pickId: pick.pickId,
          agentId: send.agentId,
          note: send.note,
          inputId: randomUUID(),
        }
      }
      result = await sendAgentInput({
        agentId: send.agentId,
        workerId: agent.workerId || workerId,
        message: formatPickMessage(pick, send.note),
        attachments: pickAttachments(pick, agent.agentProvider),
        mode: send.mode === 'send'
          ? 'queue'
          : send.mode,
        inputId: sendAttempt.inputId,
      })
    }
    catch (err) {
      if (openPick()?.pick !== pick)
        sendAttempt = undefined
      showWarnToast('Cannot send the element to the agent', err)
      throw err
    }
    sendAttempt = undefined
    if (openPick()?.pick === pick) {
      setOpenPick(undefined)
      if (send.mode === 'send' && opts.onScreen())
        opts.onShowAgent(send.agentId)
    }
    if (result.steerError !== undefined)
      showWarnToast('The element waits in the agent\'s queue, because the steer failed', result.steerError)
    else if (send.mode === 'steer' && !result.steered)
      showInfoToast('The element waits in the agent\'s queue: the agent cannot take a steer now.')
  }

  return {
    pickerActivationId,
    pickerActive: picker.active,
    pickerEnabled,
    togglePicker: picker.toggle,
    openPick,
    showPick,
    dismissPick,
    sendOpenPick,
  }
}
