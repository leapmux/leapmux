import type { Accessor } from 'solid-js'
import type { DesktopRect } from './computerGeometry'
import type { BrowserAgentDirectory } from '~/components/browser/BrowserBindMenu'
import type { Point } from '~/components/browser/browserGeometry'
import type { PickSend } from '~/components/browser/PickPopover'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ComputerPick, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { AgentInputAttachment, SendAgentInputResult } from '~/lib/sendAgentInput'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount } from 'solid-js'
import { workerComputer } from '~/api/workerRpc'
import { pluginFor } from '~/components/chat/providers/registry'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ComputerPickSchema, ComputerRectSchema, ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { isClearedComputerStatus } from '~/lib/computerStatus'
import { randomUUID } from '~/lib/idGenerator'
import { createPickerActivation } from '~/lib/pickerActivation'
import { sendAgentInput } from '~/lib/sendAgentInput'
import { formatComputerPickMessage } from './computerPickMessage'

/** A selection, with the picture that this pane cut out of its view. Only the companion reads the crop for a side chat. */
export interface PickWithPicture {
  pick: ComputerPick
  recognition?: 'pending' | 'failed' | undefined
  /** Empty for a selection without a picture. */
  cropPng: Uint8Array
}

/** The least time between two hit tests of a moving pointer. */
const HOVER_INTERVAL_MS = 90

export interface UseComputerPickerOptions {
  workerId: Accessor<string>
  tabId: Accessor<string>
  onScreen: Accessor<boolean>
  /** The pane shows the live desktop: on screen, not covered, and not behind a recording. */
  live: Accessor<boolean>
  archived: Accessor<boolean>
  accountEpoch: Accessor<number>
  state: Accessor<ComputerState | undefined>
  activeDisplayId: Accessor<string>
  agents: Accessor<BrowserAgentDirectory>
  onShowAgent: (agentId: string) => void
  /** Cut a box of the display `displayId` out of the picture that the pane shows now; undefined when it cannot. */
  captureDesktopRect: (rect: DesktopRect, displayId: string) => Promise<Uint8Array | undefined>
  root: () => HTMLDivElement | undefined
}

export interface ComputerPickerController {
  pickerActive: Accessor<boolean>
  pickerScope: Accessor<object | undefined>
  pickerEnabled: Accessor<boolean>
  hoverPick: Accessor<ComputerPick | undefined>
  openPick: Accessor<PickWithPicture | undefined>
  togglePicker: () => void
  /** `point` is in the desktop space, and `displayId` is the display of the picture that the user points at. */
  hitTestHover: (point: Point, displayId: string) => void
  clearHover: () => void
  pickAtPoint: (point: Point, displayId: string) => Promise<void>
  pickRegion: (rect: DesktopRect, cropPng: Uint8Array, displayId: string) => void
  canUseOpenPick: (open: PickWithPicture) => boolean
  dismissPick: () => void
  sendOpenPick: (open: PickWithPicture, send: PickSend) => Promise<void>
}

function computerPickAttachments({ pick, cropPng }: PickWithPicture, provider: AgentProvider | undefined): AgentInputAttachment[] {
  if (cropPng.length === 0)
    return []
  if (pluginFor(provider)?.configuration?.attachments?.image !== true)
    return []
  const suffix = (pick.refId || pick.pickId || 'region').replace(/[^\w-]/g, '_')
  return [
    {
      filename: `computer-pick-${suffix}.png`,
      mimeType: 'image/png',
      data: cropPng,
    },
  ]
}

export function useComputerPicker(opts: UseComputerPickerOptions): ComputerPickerController {
  const [hoverPick, setHoverPick] = createSignal<ComputerPick>()
  const [openPick, setOpenPick] = createSignal<PickWithPicture>()

  let sendAttempt: { pickId: string, agentId: string, note: string, inputId: string } | undefined
  let hoverReqSeq = 0
  let pointReqSeq = 0
  // One hit test runs at a time, and the next one starts at least one interval after it. The
  // newest point of that time waits, so a slow desktop does not collect questions.
  let hoverBusy = false
  let hoverTimer: ReturnType<typeof setTimeout> | undefined
  let nextHover: { point: Point, displayId: string } | undefined

  const pickerActivationId = createMemo(() => opts.state()?.pickerActivationId ?? '')
  const sessionGeneration = createMemo(() => opts.state()?.sessionGeneration ?? 0n)
  const pickerEnabled = createMemo(() => {
    const st = opts.state()
    if (opts.archived() || !opts.live() || !opts.workerId() || !st || st.privateEntry)
      return false
    return st.status === ComputerSessionStatus.ACTIVE || st.status === ComputerSessionStatus.READY
  })

  const picker = createPickerActivation({
    workerId: opts.workerId,
    tabId: opts.tabId,
    onScreen: opts.onScreen,
    reportedActivationId: pickerActivationId,
    canStart: pickerEnabled,
    setPicker: ({ workerId, ...request }) => workerComputer.setComputerPicker(workerId, request),
    onError: (starting, err) => showWarnToast(starting ? 'Cannot start Point & Ask' : 'Cannot stop Point & Ask', err),
  })

  /** Private Entry and a pause forbid each read of the desktop, also one that an earlier pick holds. */
  const isPickable = createMemo(() => {
    const st = opts.state()
    return st !== undefined && !st.privateEntry && !isClearedComputerStatus(st.status)
  })

  // What a pick belongs to. The visibility of the pane is no part of it, so the pick and
  // its note survive a switch of tabs, and also the end of the stream while the pane is
  // hidden. Each pause gives the session a new generation, which ends the pick.
  const pickSession = createMemo(() => {
    const accountEpoch = opts.accountEpoch()
    const workerId = opts.workerId()
    const tabId = opts.tabId()
    const displayId = opts.activeDisplayId()
    const generation = sessionGeneration()
    if (!workerId || !tabId || !isPickable())
      return undefined
    return { accountEpoch, workerId, tabId, displayId, generation }
  })
  type PickSession = NonNullable<ReturnType<typeof pickSession>>
  // What a new pick needs in addition: a live desktop, and a picker that runs.
  const pickerScope = createMemo(() => {
    const session = pickSession()
    const activationId = pickerActivationId()
    return session && activationId && pickerEnabled() && !picker.busy() ? { session, activationId } : undefined
  })
  type PickerScope = NonNullable<ReturnType<typeof pickerScope>>
  let openPickSession: PickSession | undefined
  const canUseOpenPick = (open: PickWithPicture) => openPick() === open
    && openPickSession !== undefined && openPickSession === pickSession()

  const clearHover = () => {
    hoverReqSeq++
    nextHover = undefined
    setHoverPick(undefined)
  }

  const hitTest = async (scope: PickerScope, point: Point, displayId: string): Promise<ComputerPick | undefined> => {
    const { workerId, tabId, generation } = scope.session
    const { pick } = await workerComputer.hitTestComputerElement(workerId, {
      tabId,
      displayId,
      x: point.x,
      y: point.y,
      expectedSessionGeneration: generation,
    })
    return pickerScope() === scope && pick?.sessionGeneration === generation && (!pick.displayId || pick.displayId === displayId)
      ? pick
      : undefined
  }

  const hitTestHover = (point: Point, displayId: string) => {
    const scope = pickerScope()
    if (!scope)
      return
    if (hoverBusy) {
      nextHover = { point, displayId }
      return
    }
    hoverBusy = true
    const interval = new Promise<void>((resolve) => {
      hoverTimer = setTimeout(resolve, HOVER_INTERVAL_MS)
    })
    const seq = ++hoverReqSeq
    const answered = hitTest(scope, point, displayId).then((pick) => {
      if (seq === hoverReqSeq)
        setHoverPick(pick)
    }).catch(() => {
      if (seq === hoverReqSeq && pickerScope() === scope)
        setHoverPick(undefined)
    })
    void Promise.all([answered, interval]).then(() => {
      hoverBusy = false
      const next = nextHover
      nextHover = undefined
      if (next)
        hitTestHover(next.point, next.displayId)
    })
  }

  onCleanup(() => {
    clearTimeout(hoverTimer)
    nextHover = undefined
  })

  const openSelection = (scope: PickerScope, selection: PickWithPicture) => {
    sendAttempt = undefined
    clearHover()
    openPickSession = scope.session
    setOpenPick(selection)
    picker.stop()
  }

  /**
   * The element at a point, with its picture. The picture comes from the view of the user, as
   * the one of a region does, so it never shows more than the user sees. A place without an
   * element has no picture.
   */
  const pickElement = async (scope: PickerScope, point: Point, displayId: string): Promise<PickWithPicture | undefined> => {
    const pick = await hitTest(scope, point, displayId)
    if (!pick)
      return undefined
    const cropPng = pick.bounds && !pick.regionPick
      ? await opts.captureDesktopRect(pick.bounds, displayId)
      : undefined
    return { pick, cropPng: cropPng ?? new Uint8Array(0) }
  }

  const pickAtPoint = async (point: Point, displayId: string): Promise<void> => {
    const scope = pickerScope()
    if (!scope)
      return
    const seq = ++pointReqSeq
    try {
      const selection = await pickElement(scope, point, displayId)
      if (selection && seq === pointReqSeq && pickerScope() === scope)
        openSelection(scope, selection)
    }
    catch (err) {
      if (seq === pointReqSeq && pickerScope() === scope)
        showWarnToast('Cannot inspect element at that point', err)
    }
  }

  const pickRegion: ComputerPickerController['pickRegion'] = (rect, cropPng, displayId) => {
    const scope = pickerScope()
    if (!scope)
      return
    const pick = create(ComputerPickSchema, {
      pickId: `region-${randomUUID()}`,
      displayId,
      role: 'region',
      name: `${Math.round(rect.width)}×${Math.round(rect.height)}`,
      bounds: create(ComputerRectSchema, rect),
      regionPick: true,
      sessionGeneration: scope.session.generation,
      capturedAtUnixMs: BigInt(Date.now()),
    })
    // Keep the same popover and its draft note while the companion reads the crop.
    const [recognized, setRecognized] = createSignal<ComputerPick | null>()
    const selection: PickWithPicture = {
      get pick() { return recognized() ?? pick },
      cropPng,
      get recognition() {
        const result = recognized()
        if (result === undefined)
          return 'pending'
        return result === null ? 'failed' : undefined
      },
    }
    openSelection(scope, selection)
    const { workerId, tabId, generation } = scope.session
    void workerComputer.hitTestComputerElement(workerId, {
      tabId,
      displayId,
      expectedSessionGeneration: generation,
      region: { bounds: pick.bounds, png: cropPng },
    }).then(({ pick: result }) => {
      if (canUseOpenPick(selection)) {
        setRecognized(result?.regionPick && result.sessionGeneration === generation && result.displayId === displayId
          ? result
          : null)
      }
    }).catch(() => {
      if (canUseOpenPick(selection))
        setRecognized(null)
    })
  }

  const dismissPick = () => {
    sendAttempt = undefined
    openPickSession = undefined
    setOpenPick(undefined)
  }

  createEffect(on(pickerScope, clearHover, { defer: true }))
  createEffect(on(pickSession, dismissPick, { defer: true }))

  onMount(() => {
    const el = opts.root()
    if (!el)
      return
    const onKeyDownCapture = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.isComposing || !picker.active())
        return
      if (e.target instanceof Element && e.target.closest('[popover], dialog'))
        return
      e.preventDefault()
      e.stopPropagation()
      picker.stop()
    }
    el.addEventListener('keydown', onKeyDownCapture, true)
    onCleanup(() => el.removeEventListener('keydown', onKeyDownCapture, true))
  })

  const sendOpenPick = async (open: PickWithPicture, send: PickSend): Promise<void> => {
    if (!canUseOpenPick(open))
      return
    const { pick } = open
    let result: SendAgentInputResult
    try {
      const agent = opts.agents().agents().find(candidate => candidate.id === send.agentId)
      if (!agent)
        throw new Error('That agent can no longer receive a pick.')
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
        workerId: agent.workerId || opts.workerId(),
        message: formatComputerPickMessage(opts.tabId(), pick, send.note),
        attachments: computerPickAttachments(open, agent.agentProvider),
        mode: send.mode === 'send' ? 'queue' : send.mode,
        inputId: sendAttempt.inputId,
      })
    }
    catch (err) {
      if (openPick() !== open)
        sendAttempt = undefined
      showWarnToast('Cannot send the picked target to the agent', err)
      throw err
    }
    sendAttempt = undefined
    if (openPick() === open) {
      dismissPick()
      if (send.mode === 'send' && opts.onScreen())
        opts.onShowAgent(send.agentId)
    }
    if (result.steerError !== undefined)
      showWarnToast('The pick waits in the agent\'s queue, because the steer failed', result.steerError)
    else if (send.mode === 'steer' && !result.steered)
      showInfoToast('The pick waits in the agent\'s queue: the agent cannot take a steer now.')
  }

  return {
    pickerActive: picker.active,
    pickerScope,
    pickerEnabled,
    hoverPick,
    openPick,
    togglePicker: picker.toggle,
    hitTestHover,
    clearHover,
    pickAtPoint,
    pickRegion,
    canUseOpenPick,
    dismissPick,
    sendOpenPick,
  }
}
