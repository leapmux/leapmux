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

interface WorkspaceSeed extends WorkspaceCreationInput {
  workspaceId: string
  layoutRetry: LayoutRetry
}

export function useWorkspaceCreation(opts: WorkspaceCreationOptions) {
  const [submitting, setSubmitting] = createSignal(false)
  const [uncertain, setUncertain] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [seed, setSeed] = createSignal<WorkspaceSeed>()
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
    setSeed(undefined)
  }
  onCleanup(reset)

  function refresh() {
    void opts.loadWorkspaces()
    void opts.loadSections()
  }

  // A successful creation can precede delivery of its first leaf. Replay
  // only that receipt to ask the Hub to drain its outbox, without repeating
  // selection, pin attachment or any other local creation effects.
  function layoutRetry(active: ReturnType<typeof capture>, workspaceId: string): LayoutRetry {
    const [busy, setBusy] = createSignal(false)
    const [failure, setFailure] = createSignal<string>()
    const retry: LayoutRetry = {
      busy,
      error: failure,
      run: async () => {
        const current = () => active.current() && seed()?.layoutRetry === retry
        if (busy() || !current())
          return
        setBusy(true)
        setFailure(undefined)
        try {
          const reply = await workspaceClient.createWorkspace(active.request, { signal: active.controller.signal })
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
          setBusy(false)
        }
      },
    }
    return retry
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
        const definite = err instanceof ConnectError && [
          Code.InvalidArgument,
          Code.NotFound,
          Code.FailedPrecondition,
          Code.AlreadyExists,
          Code.PermissionDenied,
        ].includes(err.code)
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
      if (current() && active.intent === opts.selectionIntent()) {
        setSeed({
          ...active.input,
          workspaceId,
          layoutRetry: layoutRetry(active, workspaceId),
        })
        opts.select(workspaceId)
      }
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

  return {
    createWorkspace,
    submitting,
    uncertain,
    error,
    cancel,
    reset,
    refresh,
    seed,
    clearSeed: () => setSeed(undefined),
  }
}
