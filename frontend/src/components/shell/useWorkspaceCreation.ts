import type { WorkspaceStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { createSectionStore } from '~/stores/section.store'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createSignal, onCleanup } from 'solid-js'
import { workspaceClient } from '~/api/clients'
import { generateId } from '~/lib/crdt/ops'
import { formatErrorMessage } from '~/lib/errors'

export interface WorkspaceCreationInput {
  title: string
  targetSectionId: string | null
  startPoint: WorkspaceStartPoint
  mode: 'agent' | 'terminal'
  pin: boolean
}

interface WorkspaceCreationOptions {
  sectionStore: ReturnType<typeof createSectionStore>
  loadWorkspaces: () => Promise<void>
  loadSections: () => Promise<void>
  selectionIntent: () => number
  select: (workspaceId: string) => void
}

export interface LayoutRetry {
  busy: () => boolean
  error: () => string | undefined
  run: () => Promise<void>
}

interface WorkspaceSeed {
  workspaceId: string
  startPoint: WorkspaceStartPoint
  mode: WorkspaceCreationInput['mode']
  layoutRetry: LayoutRetry
}

export interface WorkspacePinIntent {
  workspaceId: string
  workerId: string
  checkout: string
  mode: WorkspaceCreationInput['mode']
  draftId?: string
}

export interface AutoWorkspaceCreationRequest {
  title: string
  sectionId: string
  requestId: string
}

export function isDefinitiveWorkspaceCreationError(err: unknown): boolean {
  return err instanceof ConnectError && [
    Code.InvalidArgument,
    Code.NotFound,
    Code.FailedPrecondition,
    Code.AlreadyExists,
    Code.PermissionDenied,
  ].includes(err.code)
}

export function useWorkspaceCreation(opts: WorkspaceCreationOptions) {
  const [submitting, setSubmitting] = createSignal(false)
  const [uncertain, setUncertain] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [seed, setSeed] = createSignal<WorkspaceSeed>()
  const [pendingPins, setPendingPins] = createSignal<ReadonlyMap<string, WorkspacePinIntent>>(new Map())
  const [workspaceToReveal, setWorkspaceToReveal] = createSignal<string>()
  let attempt: ReturnType<typeof capture> | undefined
  let pending: Promise<boolean> | undefined

  function capture(input: WorkspaceCreationInput) {
    return {
      input: {
        ...input,
        startPoint: { ...input.startPoint },
      },
      request: {
        title: input.title,
        sectionId: input.targetSectionId ?? '',
        requestId: generateId(),
      },
      intent: opts.selectionIntent(),
      current: opts.sectionStore.captureSectionAccount(),
      controller: new AbortController(),
    }
  }

  let autoControllers = new Set<AbortController>()
  let retryControllers = new Set<AbortController>()

  function cancel() {
    attempt?.controller.abort()
    attempt = undefined
    pending = undefined
    setSubmitting(false)
    setUncertain(false)
    setError(null)
  }

  function reset() {
    cancel()
    for (const controller of autoControllers)
      controller.abort()
    autoControllers = new Set()
    for (const controller of retryControllers)
      controller.abort()
    retryControllers = new Set()
    setSeed(undefined)
    setPendingPins(new Map())
    setWorkspaceToReveal(undefined)
  }
  onCleanup(reset)

  function refresh() {
    void opts.loadWorkspaces()
    void opts.loadSections()
  }

  interface LayoutRetryTarget {
    request: { title: string, sectionId: string, requestId: string }
    current: () => boolean
  }

  // A successful creation can precede delivery of its first leaf. Replay
  // only that receipt to ask the Hub to drain its outbox, without repeating
  // selection, pin attachment or any other local creation effects.
  function layoutRetry(active: LayoutRetryTarget, workspaceId: string): LayoutRetry {
    const [busy, setBusy] = createSignal(false)
    const [failure, setFailure] = createSignal<string>()
    const retry: LayoutRetry = {
      busy,
      error: failure,
      run: async () => {
        const current = () => active.current() && seed()?.layoutRetry === retry
        if (busy() || !current())
          return
        const retryController = new AbortController()
        retryControllers.add(retryController)
        setBusy(true)
        setFailure(undefined)
        try {
          const reply = await workspaceClient.createWorkspace(active.request, { signal: retryController.signal })
          if (!current())
            return
          if (reply.workspaceId !== workspaceId)
            throw new Error('The Hub returned a different workspace.')
          refresh()
        }
        catch (err) {
          if (current())
            setFailure(formatErrorMessage(err, 'Could not load this workspace.'))
        }
        finally {
          retryControllers.delete(retryController)
          setBusy(false)
        }
      },
    }
    return retry
  }

  function revealCreatedWorkspace(
    workspaceId: string,
    target: LayoutRetryTarget,
    startPoint: WorkspaceStartPoint,
    mode: WorkspaceCreationInput['mode'],
    intent: number,
  ) {
    if (target.current() && intent === opts.selectionIntent()) {
      setSeed({
        startPoint,
        mode,
        workspaceId,
        layoutRetry: layoutRetry(target, workspaceId),
      })
      setWorkspaceToReveal(workspaceId)
      opts.select(workspaceId)
    }
  }

  async function submit(active: ReturnType<typeof capture>) {
    const current = () => attempt === active && active.current()
    let workspaceId: string
    try {
      const reply = await workspaceClient.createWorkspace(active.request, { signal: active.controller.signal })
      if (!reply.workspaceId)
        throw new Error('The Hub returned no workspace ID.')
      workspaceId = reply.workspaceId
    }
    catch (err) {
      if (current()) {
        const definite = isDefinitiveWorkspaceCreationError(err)
        if (definite)
          attempt = undefined
        setUncertain(!definite)
        setError(formatErrorMessage(err, 'Failed to create workspace'))
      }
      return false
    }
    if (!current())
      return false

    // Start both reads before dismissing the dialog. Otherwise automatic
    // selection can discard the new ID while the sidebar still lists old IDs.
    batch(() => {
      refresh()
      const { startPoint, pin, mode } = active.input
      if (pin && startPoint.kind === 'repo' && startPoint.gitToplevel && startPoint.workerId) {
        setPendingPins(old => new Map(old).set(workspaceId, {
          workspaceId,
          workerId: startPoint.workerId,
          checkout: startPoint.gitToplevel,
          mode,
        }))
      }
      if (current())
        revealCreatedWorkspace(workspaceId, active, startPoint, mode, active.intent)
      attempt = undefined
      setUncertain(false)
    })
    return true
  }

  function createWorkspace(input: WorkspaceCreationInput): Promise<boolean> {
    if (pending)
      return pending
    attempt ??= capture(input)
    const active = attempt
    if (!active.current())
      return Promise.resolve(false)
    setSubmitting(true)
    setError(null)
    const result = submit(active).finally(() => {
      if (pending === result) {
        pending = undefined
        setSubmitting(false)
      }
    })
    pending = result
    return result
  }

  function attachPinDraft(workspaceId: string, draftId: string) {
    setPendingPins((old) => {
      const pin = old.get(workspaceId)
      return pin
        ? new Map(old).set(workspaceId, { ...pin, draftId })
        : old
    })
  }

  function takePendingPin(workspaceId: string) {
    const pin = pendingPins().get(workspaceId)
    if (pin) {
      setPendingPins((old) => {
        const next = new Map(old)
        next.delete(workspaceId)
        return next
      })
    }
    return pin
  }

  /**
   * Create a workspace automatically when launching a tab from the no-workspace
   * welcome view, reusing the same layout-retry and sidebar-reveal flow without
   * opening a second seeded draft.
   */
  async function createWorkspaceForLaunch(request: AutoWorkspaceCreationRequest): Promise<string | undefined> {
    const target: LayoutRetryTarget = {
      request,
      current: opts.sectionStore.captureSectionAccount(),
    }
    const intent = opts.selectionIntent()
    const controller = new AbortController()
    if (!target.current())
      return undefined
    autoControllers.add(controller)
    try {
      const reply = await workspaceClient.createWorkspace(request, { signal: controller.signal })
      if (!reply.workspaceId)
        throw new Error('The Hub returned no workspace ID.')
      if (!target.current())
        return undefined
      const workspaceId = reply.workspaceId
      batch(() => {
        refresh()
        revealCreatedWorkspace(workspaceId, target, { kind: 'directory' }, 'agent', intent)
      })
      return workspaceId
    }
    finally {
      autoControllers.delete(controller)
    }
  }

  return {
    createWorkspace,
    createWorkspaceForLaunch,
    submitting,
    uncertain,
    error,
    cancel,
    reset,
    refresh,
    seed,
    pendingPins,
    attachPinDraft,
    takePendingPin,
    clearSeed: () => setSeed(undefined),
    workspaceToReveal,
    clearReveal: () => setWorkspaceToReveal(undefined),
  }
}
