import type { PreviewDiagnostic, PreviewRequest, PreviewRequestIdentity, ProjectionControlValue, ProjectionEvent, ProjectionPatch } from './artifactHtmlProtocol'
import type { readPreviewTree } from './artifactHtmlValidation'
import { HTML_PREVIEW_LIMITS, matchesPreviewIdentity, projectionUpdateTargets } from './artifactHtmlProtocol'
import { readPreviewDiagnostic, readProjectionPatches, readPreviewTree as validateTree } from './artifactHtmlValidation'

type RequestPayload<T = PreviewRequest> = T extends PreviewRequest ? Omit<T, keyof PreviewRequestIdentity> : never
type Tree = NonNullable<ReturnType<typeof readPreviewTree>>
interface TimerUpdate {
  id: string
  schedule: boolean
  delayMs: number
  animationFrame: boolean
}
interface PreviewTimer {
  animationFrame: boolean
  remainingMs: number
  scheduled?: { deadline: number, cancel: () => void } | undefined
}
interface Outstanding {
  request: PreviewRequest
  watchdog: ReturnType<typeof setTimeout>
  tree?: Tree
  patches?: ProjectionPatch[]
  logs: string[]
  timers: TimerUpdate[]
}

interface PreviewClientCallbacks {
  onTree: (tree: Tree) => void
  onPatches: (patches: readonly ProjectionPatch[]) => void
  onLog: (lines: readonly string[]) => void
  onReady: () => void
  onStarted: () => void
  onFailure: (diagnostic: PreviewDiagnostic) => void
}

const requestInterval = Math.ceil(1000 / HTML_PREVIEW_LIMITS.rate)
const timerId = (id: unknown): id is string => typeof id === 'string' && /^[1-9]\d{0,9}$/u.test(id)

function createPreviewWorker(): Worker {
  return new Worker(new URL('./artifactHtmlWorker.ts', import.meta.url), { type: 'module', name: 'LeapMux artifact preview' })
}

/** A private port carries one outstanding operation. A watchdog retires the whole Worker. */
export function createArtifactHtmlWorkerClient(
  previewId: string,
  runGeneration: number,
  markup: string,
  reducedMotion: boolean,
  callbacks: PreviewClientCallbacks,
  createWorker: () => Worker = createPreviewWorker,
) {
  const worker = createWorker()
  const { port1, port2 } = new MessageChannel()
  const connection = { previewId, runGeneration, requestId: 0 }
  const queue: (RequestPayload | { type: 'prepare', controls: readonly ProjectionControlValue[] })[] = []
  const timers = new Map<string, PreviewTimer>()
  let targets = projectionUpdateTargets([])
  let stopped = false
  let connected = false
  let ready = false
  let active = false
  let didRequestStart = false
  let motionReduced = reducedMotion
  let requestId = 0
  let nextOperationTime = 0
  let nextOperation: ReturnType<typeof setTimeout> | undefined
  let pending: Outstanding | undefined
  let interpreterWatchdog: ReturnType<typeof setTimeout> | undefined
  const startupWatchdog = setTimeout(fail, HTML_PREVIEW_LIMITS.startupTimeoutMs, 'The isolated preview Worker could not be started.')

  function retire() {
    if (stopped)
      return
    stopped = true
    clearTimeout(startupWatchdog)
    clearTimeout(interpreterWatchdog)
    clearTimeout(nextOperation)
    if (pending)
      clearTimeout(pending.watchdog)
    pending = undefined
    queue.length = 0
    for (const timer of timers.values())
      timer.scheduled?.cancel()
    timers.clear()
    port1.close()
    worker.terminate()
  }

  function fail(reason: string | PreviewDiagnostic) {
    if (stopped)
      return
    retire()
    callbacks.onFailure(typeof reason === 'string'
      ? { reason }
      : reason)
  }

  function pump() {
    if (!connected || stopped || pending || interpreterWatchdog !== undefined || nextOperation !== undefined || queue.length === 0)
      return
    const delay = Math.max(0, nextOperationTime - performance.now())
    if (delay > 0) {
      nextOperation = setTimeout(() => {
        nextOperation = undefined
        pump()
      }, delay)
      return
    }
    const payload = queue.shift()!
    if (payload.type === 'prepare') {
      interpreterWatchdog = setTimeout(fail, HTML_PREVIEW_LIMITS.startupTimeoutMs, 'The isolated preview interpreter could not be loaded.')
      port1.postMessage({
        ...connection,
        ...payload,
      })
      return
    }
    if (payload.type === 'timer')
      timers.delete(payload.timerId)
    const request: PreviewRequest = {
      ...payload,
      previewId,
      runGeneration,
      requestId: ++requestId,
    }
    nextOperationTime = performance.now() + requestInterval
    // Allow the full script slice in addition to Worker setup and message delivery.
    const scriptMs = request.type === 'start' || request.type === 'input' || request.type === 'timer'
      ? HTML_PREVIEW_LIMITS.sliceMs
      : 0
    pending = {
      request,
      watchdog: setTimeout(fail, HTML_PREVIEW_LIMITS.requestTimeoutMs + scriptMs, 'The preview stopped responding.'),
      logs: [],
      timers: [],
    }
    port1.postMessage(request)
  }

  function enqueue(request: RequestPayload): void {
    if (stopped)
      return
    const lastRequest = queue.at(-1)
    if (request.type === 'input' && request.event === 'input' && lastRequest?.type === 'input' && lastRequest.event === 'input'
      && lastRequest.nodeId === request.nodeId) {
      queue[queue.length - 1] = request
      return
    }
    if (queue.length >= HTML_PREVIEW_LIMITS.timers + 4) {
      fail('The preview received too many operations.')
      return
    }
    queue.push(request)
    pump()
  }

  function scheduleTimer(id: string, timer: PreviewTimer) {
    const deadline = performance.now() + timer.remainingMs
    const scheduled = {
      deadline,
      cancel: timer.animationFrame
        ? startFrame()
        : startTimeout(),
    }
    timer.scheduled = scheduled

    function tick() {
      if (timer.scheduled !== scheduled)
        return
      timer.scheduled = undefined
      timer.remainingMs = 0
      enqueue({ type: 'timer', timerId: id })
    }

    function startFrame() {
      const handle = requestAnimationFrame(tick)
      return () => cancelAnimationFrame(handle)
    }
    function startTimeout() {
      const handle = setTimeout(tick, timer.remainingMs)
      return () => clearTimeout(handle)
    }
  }

  function updateTimer(update: TimerUpdate): boolean {
    if (!update.schedule) {
      timers.get(update.id)?.scheduled?.cancel()
      timers.delete(update.id)
      const queued = queue.findIndex(request => request.type === 'timer' && request.timerId === update.id)
      if (queued !== -1)
        queue.splice(queued, 1)
      return true
    }
    if (timers.has(update.id) || timers.size >= HTML_PREVIEW_LIMITS.timers)
      return false
    const timer = { remainingMs: update.delayMs, animationFrame: update.animationFrame }
    timers.set(update.id, timer)
    if (!motionReduced)
      scheduleTimer(update.id, timer)
    return true
  }

  function receive(message: MessageEvent<unknown>) {
    if (stopped)
      return
    if (matchesPreviewIdentity(message.data, connection)) {
      if (!connected && message.data.type === 'ready') {
        connected = true
        clearTimeout(startupWatchdog)
        queue.unshift({ type: 'init', markup, reducedMotion: motionReduced })
        pump()
      }
      else if (interpreterWatchdog !== undefined) {
        if (message.data.type !== 'prepared')
          return fail('The isolated preview interpreter could not be loaded.')
        clearTimeout(interpreterWatchdog)
        interpreterWatchdog = undefined
        enqueue({ type: 'start' })
      }
      return
    }
    const current = pending
    if (current === undefined || !matchesPreviewIdentity(message.data, current.request))
      return
    const frame = message.data
    const invalid = () => fail('The preview returned an invalid update.')
    switch (frame.type) {
      case 'tree': {
        const tree = current.request.type === 'init' && !current.tree
          ? validateTree(frame)
          : undefined
        if (!tree)
          return invalid()
        current.tree = tree
        break
      }
      case 'patch': {
        const patches = current.request.type !== 'init' && !current.patches
          ? readProjectionPatches(frame.ops, targets)
          : undefined
        if (!patches)
          return invalid()
        current.patches = patches
        break
      }
      case 'log':
        if (current.request.type === 'init' || typeof frame.text !== 'string' || frame.text.length > 512 || current.logs.length >= HTML_PREVIEW_LIMITS.maxPatches)
          return invalid()
        current.logs.push(frame.text)
        break
      case 'timerScheduled':
        if (current.request.type === 'init' || !timerId(frame.timerId) || typeof frame.delayMs !== 'number'
          || !Number.isInteger(frame.delayMs) || frame.delayMs < 0 || frame.delayMs > 60000
          || typeof frame.frame !== 'boolean' || current.timers.length >= HTML_PREVIEW_LIMITS.maxPatches) {
          return invalid()
        }
        current.timers.push({
          id: frame.timerId,
          schedule: true,
          delayMs: frame.delayMs,
          animationFrame: frame.frame,
        })
        break
      case 'timerCancelled':
        if (current.request.type === 'init' || !timerId(frame.timerId) || current.timers.length >= HTML_PREVIEW_LIMITS.maxPatches)
          return invalid()
        current.timers.push({
          id: frame.timerId,
          schedule: false,
          delayMs: 0,
          animationFrame: false,
        })
        break
      case 'failure': {
        const diagnostic = readPreviewDiagnostic(frame)
        return diagnostic
          ? fail(diagnostic)
          : invalid()
      }
      case 'done':
        clearTimeout(current.watchdog)
        pending = undefined
        if (current.request.type === 'init') {
          if (!current.tree)
            return invalid()
          targets = projectionUpdateTargets(current.tree.nodes)
          ready = true
          callbacks.onTree(current.tree)
          callbacks.onReady()
        }
        if (!current.timers.every(updateTimer))
          return invalid()
        if (current.patches)
          callbacks.onPatches(current.patches)
        if (current.logs.length)
          callbacks.onLog(current.logs)
        if (current.request.type === 'start') {
          active = true
          callbacks.onStarted()
        }
        pump()
        break
      default:
        return invalid()
    }
  }

  worker.onerror = () => fail('The isolated preview is unavailable on this surface.')
  worker.onmessageerror = () => fail('The preview Worker could not read its private messages.')
  port1.onmessage = receive
  port1.onmessageerror = () => fail('The preview Worker returned unreadable data.')
  try {
    // The browser loads the Worker module before the port can receive a
    // request. Its startup deadline is independent of the operation watchdog.
    worker.postMessage({ type: 'connect-artifact-preview', previewId, runGeneration }, [port2])
  }
  catch {
    port2.close()
    fail('The preview Worker could not be started.')
  }

  return {
    start(controls: readonly ProjectionControlValue[]) {
      if (ready && !stopped && !didRequestStart) {
        didRequestStart = true
        // Load the interpreter only after Run. Authored operations keep their
        // own, shorter watchdog once the Worker has finished loading it.
        queue.push({ type: 'prepare', controls })
        pump()
      }
    },
    input(nodeId: string, event: ProjectionEvent, value?: string, checked?: boolean) {
      if (active && targets.elements.has(nodeId)) {
        enqueue({
          type: 'input',
          nodeId,
          event,
          value,
          checked,
        })
      }
    },
    motion(reducedMotion: boolean) {
      if (stopped || motionReduced === reducedMotion)
        return
      motionReduced = reducedMotion
      if (reducedMotion) {
        const now = performance.now()
        for (const timer of timers.values()) {
          if (timer.scheduled) {
            timer.remainingMs = Math.max(0, timer.scheduled.deadline - now)
            timer.scheduled.cancel()
            timer.scheduled = undefined
          }
        }
        for (let index = queue.length - 1; index >= 0; index--) {
          if (queue[index]?.type === 'timer')
            queue.splice(index, 1)
        }
      }
      enqueue({ type: 'motion', reducedMotion })
      if (!reducedMotion && !stopped) {
        for (const [id, timer] of timers)
          scheduleTimer(id, timer)
      }
    },
    dispose: retire,
  }
}
