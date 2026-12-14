import type { Accessor } from 'solid-js'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { equals } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, getOwner, onCleanup, onMount, untrack } from 'solid-js'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { useWorkerHomeDir } from '~/hooks/useWorkerHomeDir'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { deriveCurrentSshGatewayWorkers } from '~/lib/sshGateways'
import { resolveDefaultWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { resetOnlinePrefetch, shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'

export interface WorkerDialogContextOptions {
  exact?: boolean
  preselectedWorkerId?: string
  defaultWorkingDir?: string
  /**
   * Whether the context may populate an empty working directory from the
   * Worker's remembered last launch directory or its home directory.
   * Defaults to `true` when omitted.
   */
  suggestDefaultDir?: boolean | Accessor<boolean>
  /**
   * Optional caller-owned per-Worker in-session directory lookup (such as a
   * draft form's `directoriesByWorker`). When provided, the context reads
   * per-Worker session memory from this lookup instead of keeping a second
   * internal map.
   */
  readSessionDir?: (workerId: string) => string | undefined
  /** A fixed Worker for one dialog mode. The ordinary selection stays available in other modes. */
  fixedWorkerId?: Accessor<string | undefined>
  /**
   * When set, the dialog is locked to this worker — `listWorkers` is
   * skipped (no fleet round-trip, no per-worker system-info fan-out) and
   * only this worker's system info is fetched on demand. Use for a dialog
   * that renders no worker selector but still needs the rest of this context
   * (`ChangeBranchDialog`). A dialog that wants the home directory ALONE calls
   * `useWorkerHomeDir` instead — see `DeleteBranchDialog`.
   */
  singleWorkerId?: string
  /**
   * Sink for the `listWorkers` failure path. The dialog wires this to
   * its `useDialogSubmit` error setter so a fleet-listing failure shows
   * up in the same error slot as a submit failure. Receives a fully
   * formatted, user-facing string; defaults to a no-op when omitted (the
   * caller has chosen not to surface load errors).
   */
  onError?: (message: string) => void
}

/**
 * Worker-targeting dialog context: bundles worker selection and the
 * working directory for dialogs that target a single worker. Git-mode
 * state lives next door in `useGitModeState`; `useWorkerDialog` composes
 * the two as siblings so each concern stays independently testable.
 *
 * Auth and worker-info access are NOT exposed via the returned object:
 * dialogs use auth/workspace context directly (they're already inside a Solid
 * component scope) and read the {@link workerInfoStore} singleton
 * directly when they need worker metadata beyond `getHomeDir()`. The
 * single convenience kept here is `getHomeDir()`, bound to the
 * currently-selected workerId so dialogs that pass it through to
 * `homeDir` props don't have to thread the worker id alongside.
 *
 * Submit / load errors are NOT owned here — callers pair this with
 * `useDialogSubmit` and pass its `setError` via `options.onError`, so
 * the dialog has one error sink shared across submit failures and
 * fleet-list failures.
 *
 * Lifecycle-scoped helpers live outside — `useGitPathInfo`,
 * `useAgentProviderSelection`, `useAvailableShells` — so each consumer
 * owns its own loading state and the spinner UX lives with the caller.
 */
export function createWorkerDialogContext(options: WorkerDialogContextOptions = {}) {
  const locked = options.singleWorkerId !== undefined
  const registry = useWorkerRegistry()
  const useRegistry = !locked && registry !== undefined

  // Workers come back as freshly-deserialized proto objects on every
  // listWorkers() call, even when nothing has changed. Stabilize the
  // object identity by id so the dialog's <For> doesn't unmount and
  // remount every row on each refresh. By value: `createdAt` and
  // `lastSeenAt` are nested Timestamp messages that every reply decodes
  // afresh, so the default shallow comparison never matched.
  const workerIdentity = createIdentityCache<Worker>({
    keyOf: w => w.id,
    equals: (cached, fresh) => equals(WorkerSchema, cached, fresh),
  })
  const [localAllWorkers, setLocalAllWorkers] = createSignal<Worker[]>([])
  const [localWorkers, setLocalWorkers] = createSignal<Worker[]>([])
  const [localLoaded, setLocalLoaded] = createSignal(locked)

  const allWorkers = useRegistry
    ? registry.workers
    : localAllWorkers
  const workers = useRegistry
    ? createMemo(() => registry.workers().filter(b => b.online))
    : localWorkers
  const workersLoaded = useRegistry
    ? registry.loaded
    : localLoaded

  // singleWorkerId seeds workerId synchronously so dialogs locked to a
  // worker render against it from the first paint — no flash of empty
  // state while listWorkers would have been resolving.
  const initialWorkerId = options.singleWorkerId ?? (options.exact ? options.preselectedWorkerId : undefined) ?? ''
  const [selectedWorkerId, setRawWorkerId] = createSignal(initialWorkerId)
  const workerId = () => options.fixedWorkerId?.() ?? selectedWorkerId()

  // Per-session memory of each Worker's working directory for standalone
  // callers (skipped when the caller owns session memory via `readSessionDir`).
  const dirsByWorker = new Map<string, string>()
  const readSessionDir = (wid: string): string | undefined => (
    options.readSessionDir
      ? options.readSessionDir(wid)
      : dirsByWorker.get(wid)
  )
  const canSuggestDefaultDir = (): boolean => {
    if (typeof options.suggestDefaultDir === 'function')
      return options.suggestDefaultDir()
    return options.suggestDefaultDir ?? true
  }
  const initialDefaultDir = options.defaultWorkingDir ?? ''
  let awaitingDefaultDir = !initialDefaultDir
  let userEditedDir = Boolean(initialDefaultDir)

  function resolveDirForWorker(wid: string): { dir: string, awaitingHome: boolean } {
    if (!wid)
      return { dir: '', awaitingHome: false }
    const sessionDir = readSessionDir(wid)
    if (sessionDir !== undefined)
      return { dir: sessionDir, awaitingHome: false }
    if (!canSuggestDefaultDir())
      return { dir: '', awaitingHome: false }
    const home = untrack(() => workerInfoStore.getHomeDir(wid))
    const dir = resolveDefaultWorkerDirectory(wid, home)
    if (dir)
      return { dir, awaitingHome: false }
    return { dir: '', awaitingHome: true }
  }

  const initialResolution = initialDefaultDir
    ? { dir: initialDefaultDir, awaitingHome: false }
    : (initialWorkerId
        ? resolveDirForWorker(initialWorkerId)
        : { dir: '', awaitingHome: true })
  awaitingDefaultDir = initialResolution.awaitingHome
  const [selectedWorkingDir, setSelectedWorkingDir] = createSignal(initialResolution.dir)
  const [fixedWorkingDir, setFixedWorkingDir] = createSignal(initialDefaultDir)
  const workingDir = () => options.fixedWorkerId?.()
    ? fixedWorkingDir()
    : selectedWorkingDir()
  const applyResolvedDir = (wid: string) => {
    const resolved = resolveDirForWorker(wid)
    awaitingDefaultDir = resolved.awaitingHome
    userEditedDir = readSessionDir(wid) !== undefined
    setSelectedWorkingDir(resolved.dir)
  }
  const setWorkingDir = (path: string) => {
    if (options.fixedWorkerId?.()) {
      setFixedWorkingDir(path)
      return
    }
    awaitingDefaultDir = false
    userEditedDir = true
    setSelectedWorkingDir(path)
  }

  // Wrap the setter so dialogs constructed with singleWorkerId really
  // are locked: a stray setWorkerId('other') would otherwise fire the
  // workerInfo createEffect for an unintended worker and desync any
  // sibling state (PushBranchButton's props.workerId, the dispatch
  // baseArgs, etc.) that still reads from the caller's `props.workerId`.
  // Reject the write loudly so the violation surfaces during development
  // instead of silently corrupting the dialog's worker view.
  const setWorkerId = options.singleWorkerId !== undefined
    ? (id: string): void => {
        if (id !== options.singleWorkerId) {
          throw new Error(
            `createWorkerDialogContext: setWorkerId(${id!}) rejected — dialog is locked to ${options.singleWorkerId}`,
          )
        }
        setRawWorkerId(id)
      }
    : (id: string): void => {
        const prev = untrack(selectedWorkerId)
        if (prev === id)
          return
        // Never cache an unresolved empty string while waiting for homeDir so
        // switching away and back still populates the default directory once ready.
        if (prev && !options.readSessionDir && !awaitingDefaultDir)
          dirsByWorker.set(prev, untrack(selectedWorkingDir))
        batch(() => {
          setRawWorkerId(id)
          applyResolvedDir(id)
        })
      }
  const [workersRefreshing, setWorkersRefreshing] = createSignal(false)

  // Owner-scoped disposal guard. A dialog dismissed before listWorkers
  // resolves would otherwise still write setWorkers / setWorkerId on a
  // disposed scope (Solid logs a 'computation outside reactive context'
  // warning). All the other RPCs in this PR route through
  // createGuardedFetch's owner-cleanup abort; this is the one that
  // doesn't, so guard it manually.
  let disposed = false
  if (getOwner()) {
    onCleanup(() => {
      disposed = true
    })
  }

  function applyAutoSelect(online: readonly Worker[]): void {
    if (online.length === 0 || untrack(selectedWorkerId))
      return
    // Prefer the caller's preselected worker when it's online; fall
    // back to the first online worker otherwise.
    const preferred = options.preselectedWorkerId
      ? online.find(b => b.id === options.preselectedWorkerId)
      : undefined
    const chosen = preferred ?? online[0]
    if (chosen === undefined)
      return
    const substituted = Boolean(options.preselectedWorkerId && !preferred)
    batch(() => {
      setRawWorkerId(chosen.id)
      // The worker and the directory are ONE choice. A caller that gives both
      // means "this directory ON THAT MACHINE"; when the machine turns out to
      // be offline and another is substituted, never carry over the old machine's
      // path -- switch to the substituted Worker's remembered directory or home
      // directory instead. Also resolve the default directory for untargeted
      // opens (no `defaultWorkingDir`).
      if (substituted || (!untrack(selectedWorkingDir) && awaitingDefaultDir))
        applyResolvedDir(chosen.id)
    })
  }

  if (useRegistry) {
    createEffect(() => {
      applyAutoSelect(workers())
    })
    let lastReportedError: string | null = null
    createEffect(() => {
      const err = registry.error()
      if (err && err !== lastReportedError) {
        lastReportedError = err
        options.onError?.(err)
      }
      else if (!err) {
        lastReportedError = null
      }
    })
  }

  // Generation counter for standalone fetchWorkers concurrency. The onMount
  // fetch and refreshWorkers can overlap, and listWorkers has no
  // AbortController plumbing. Bump the gen on every call; only the latest
  // generation is allowed to commit writes.
  let fetchGen = 0

  const fetchWorkers = async () => {
    if (useRegistry) {
      await registry.refetch()
      return workers().length > 0
    }
    const gen = ++fetchGen
    try {
      const fetched = await listAllWorkers()
      if (disposed || gen !== fetchGen)
        return false
      const all = workerIdentity.stabilize(fetched)
      const online = all.filter(b => b.online)
      setLocalAllWorkers(all)
      setLocalWorkers(online)
      setLocalLoaded(true)
      applyAutoSelect(online)
      return online.length > 0
    }
    catch (e) {
      if (disposed || gen !== fetchGen)
        return false
      setLocalLoaded(true)
      options.onError?.(formatErrorMessage(e, 'Failed to load workers'))
      return false
    }
  }

  // Only the SELECTED worker's system info is fetched eagerly — that's what
  // DirectorySelector / GitOptions need for `homeDir` on the first paint. Info
  // for the rest of the online fleet is prefetched lazily by
  // `prefetchOnlineWorkerInfos` (wired to the WorkerSelector menu's `onOpen`)
  // so a 10-worker fleet doesn't pay 10 E2EE handshakes at dialog open just to
  // populate menu labels the user may never see.
  //
  // `useWorkerHomeDir` owns that fetch and its dispose guard, so a dialog that
  // needs the home directory alone (the delete dialog, the last-tab prompt)
  // calls the hook without dragging in the worker list. It tracks `workerId`
  // reactively, so a worker swap updates every consumer when the new worker's
  // info lands.
  const getHomeDir = useWorkerHomeDir(workerId)

  // When a Worker had no remembered directory and its homeDir was not cached
  // yet at open or switch time — or when suggestion eligibility turns true
  // while the directory is still unset — populate from the remembered directory
  // or the Worker user's home directory (unless the user already edited it).
  createEffect(() => {
    const wid = workerId()
    const home = getHomeDir()
    const canSuggest = canSuggestDefaultDir()
    if (!wid || !canSuggest || options.fixedWorkerId?.())
      return
    if (untrack(selectedWorkingDir) || readSessionDir(wid) !== undefined)
      return
    if (!awaitingDefaultDir && userEditedDir)
      return
    const resolved = resolveDefaultWorkerDirectory(wid, home)
    if (!resolved) {
      awaitingDefaultDir = true
      return
    }
    awaitingDefaultDir = false
    setSelectedWorkingDir(resolved)
  })

  // Idempotent guard for the lazy fleet prefetch. The "already fanned
  // out for this id" set lives at module scope in `workerInfo.store`,
  // so a second or third dialog opened during the same session reuses
  // the prior dialog's work instead of re-fanning the whole online
  // fleet every time the WorkerSelector menu opens. Per-worker freshness is still
  // enforced inside `fetchWorkerInfo` (FRESH_TTL_MS), so a stale entry
  // can refresh independently of this gate.
  const prefetchOnlineWorkerInfos = () => {
    if (disposed)
      return
    for (const w of workers()) {
      if (w.id === workerId())
        continue
      if (shouldPrefetchOnline(w.id))
        workerInfoStore.fetchWorkerInfo(w.id)
    }
  }

  // Fetch on mount only when running standalone outside WorkerRegistryProvider.
  // Inside AppShell, the shared registry already keeps the list live through
  // `workersChanged` events and only needs a refresh if not yet loaded.
  onMount(async () => {
    if (locked)
      return
    if (useRegistry) {
      if (!registry.loaded())
        await registry.refetch()
      return
    }
    await fetchWorkers()
  })

  const refreshWorkers = async () => {
    if (disposed)
      return
    setWorkersRefreshing(true)
    try {
      if (locked) {
        // No fleet listing to refresh; just refetch the locked worker's
        // system info in case anything (e.g. version) has changed.
        await workerInfoStore.fetchWorkerInfo(options.singleWorkerId!)
        return
      }
      // Manual refresh = "give me fresh data now." Clear the module-
      // level prefetch guard so the next WorkerSelector open re-fans
      // the fleet (other dialogs sharing the guard pick up the fresh
      // data on their next prefetch tick too).
      resetOnlinePrefetch()
      await fetchWorkers()
    }
    finally {
      // Skip the setSignal write if the owner disposed mid-flight;
      // otherwise Solid logs a "computation outside reactive context"
      // warning when the finally clause runs after cleanup.
      if (!disposed)
        setWorkersRefreshing(false)
    }
  }

  const onSshWorkerConnected = async (connectedWorkerId: string) => {
    if (disposed || !connectedWorkerId)
      return
    await fetchWorkers()
    if (!disposed && !locked)
      setWorkerId(connectedWorkerId)
  }

  const sshGatewayWorkers = createMemo(() => deriveCurrentSshGatewayWorkers(workers()))

  return {
    // Worker selection
    workerId,
    setWorkerId,
    workers,
    allWorkers,
    workersLoaded,
    workersRefreshing,
    refreshWorkers,
    prefetchOnlineWorkerInfos,
    sshHosts: sshHostsStore.hosts,
    sshGatewayWorkers,
    sshAvailable: () => sshGatewayWorkers().length > 0,
    onSshWorkerConnected,
    // Working dir
    workingDir,
    setWorkingDir,
    // Worker info (focused accessor; full store access is via the
    // workerInfoStore singleton import).
    getHomeDir,
  }
}

export type WorkerDialogContext = ReturnType<typeof createWorkerDialogContext>
