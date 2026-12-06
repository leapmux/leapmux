import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ActionModalStep } from './SetupActionDialog'
import type { DestinationHistory, MemberResult } from './setupHistory'
import type { BackupComparison } from './SetupResults'
import type { ReviewedDestination } from './SetupReview'
import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { InspectSetupResponse, SetupIntent, SetupPredecessor, SetupReceipt, SetupRepair, SetupResource, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { create } from '@bufbuild/protobuf'
import { batch, createMemo, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { checkedReceipt, inspectDestinations, reconcileSetupRoutes, reviewedRequest, setupClient, setupPickerRoutes, visitSetupDestinations } from '~/api/developerTools'
import { Alert } from '~/components/common/Alert'
import { useAuth } from '~/context/AuthContext'
import { SetupAction, SetupEditDecision, SetupIntentSchema, SetupMode, SetupPredecessorSchema, SetupRecovery, SetupRepairSchema, SetupRunState, SetupSuggestion, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { ChannelError } from '~/lib/channelError'
import { setupSession } from '~/lib/developerToolsReceipts'
import { formatErrorMessage } from '~/lib/errors'
import { randomUUID } from '~/lib/idGenerator'
import { DestinationPicker } from './DestinationPicker'
import * as styles from './DeveloperTools.css'
import { RepairDialog } from './RepairDialog'
import { SetupActionDialog } from './SetupActionDialog'
import { admissionConfirmed, discoverHistory, hasFinished, matchingDestination, memberFor, readMember, readOperation, settledVerification, verificationReceipt } from './setupHistory'
import { SetupHistoryDialog } from './SetupHistoryDialog'
import { isUninstallMode, optionCaseToTool } from './setupPresentation'
import { SetupErrorAlert } from './SetupPrimitives'
import { SetupStatus } from './SetupStatus'
import { directFields, initialTask, projectChoices, projectDirectEdit, selectedDirectResourceRevisions, selectedResourceRevisions } from './sharedChoices'

type ReturnView = 'status' | 'results'
interface ModalState { kind: 'uninstall' | 'review' | 'results' | 'history' }

interface ReviewReturn {
  view: ReturnView
  selection: string[]
  trigger: HTMLElement
}
interface ReviewScope {
  route: string
  destinationId: string
  recoveryScopeId: string
}
interface ScopedDecisions {
  scope: ReviewScope
  repairs: SetupRepair[]
  predecessors: SetupPredecessor[]
  protectedFiles?: ReadonlyMap<string, string> | undefined
}
interface DirectReviewDraft {
  kind: 'direct'
  returnTo: ReviewReturn
  selection: string[]
  overrides: Overrides
  decisions?: ScopedDecisions | undefined
}
interface EditableReviewDraft {
  kind: 'editable'
  returnTo: ReviewReturn
  selection: string[]
  mode: SetupMode
  task: Overrides
  overrides: Overrides
  decisions?: ScopedDecisions | undefined
}
interface ReviewedIntent {
  destination: SetupDestination
  intent: SetupIntent
}
interface ExactReviewDraft {
  kind: 'exact'
  returnTo: ReviewReturn
  reviewed: ReviewedIntent
}
type ReviewDraft = DirectReviewDraft | EditableReviewDraft | ExactReviewDraft

interface RepairReview {
  draft: ReviewDraft
  reviewed: ReviewedIntent
  resource: SetupResource
  trigger: HTMLElement
}

function reviewScope(destination: SetupDestination): ReviewScope {
  const { destinationId, recoveryScopeId } = destination.inventory!
  return { route: destination.route, destinationId, recoveryScopeId }
}

function matchesReviewScope(destination: SetupDestination, scope: ReviewScope) {
  return destination.route === scope.route
    && destination.inventory?.destinationId === scope.destinationId
    && destination.inventory?.recoveryScopeId === scope.recoveryScopeId
}

function keepOnly(decisions: ScopedDecisions): ScopedDecisions {
  return {
    ...decisions,
    repairs: decisions.repairs.filter(repair => repair.decision === SetupEditDecision.KEEP),
    protectedFiles: undefined,
  }
}

function guardDecisionsForSelection(decisions: ScopedDecisions | undefined, ids: string[]): ScopedDecisions | undefined {
  if (!decisions)
    return undefined
  if (!ids.includes(decisions.scope.route))
    return undefined
  if (ids.length !== 1)
    return keepOnly(decisions)
  return decisions
}

function retainDecisions(
  decisions: ScopedDecisions,
  host: InspectSetupResponse,
  overrides: Overrides,
  singleDestination: boolean,
  filesFor: (host: InspectSetupResponse, overrides: Overrides) => Map<string, string> = selectedResourceRevisions,
): ScopedDecisions {
  if (!decisions.repairs.length)
    return decisions
  const files = filesFor(host, overrides)
  const approved = decisions.protectedFiles
  const stillApproved = singleDestination && approved?.size === files.size && [...files].every(([id, revision]) => approved?.get(id) === revision)
  return {
    ...decisions,
    repairs: decisions.repairs.filter(repair => files.get(repair.resourceId) === repair.revision
      && (repair.decision === SetupEditDecision.KEEP || stillApproved)),
    protectedFiles: stillApproved ? approved : undefined,
  }
}

function markConfirmed(batches: SetupBatch[], batchId: string, member: SetupMember, operationId: string): SetupBatch[] {
  return batches.map((b) => {
    if (b.batchId !== batchId)
      return b
    return {
      ...b,
      destinations: b.destinations.map((m) => {
        if (m.destinationId !== member.destinationId
          || m.workerId !== member.workerId
          || m.operationId !== member.operationId
          || m.recoveryScopeId !== member.recoveryScopeId) {
          return m
        }
        const confirmed = m.confirmedOperationIds ?? []
        if (confirmed.includes(operationId))
          return m
        return {
          ...m,
          confirmedOperationIds: [...confirmed, operationId],
        }
      }),
    }
  })
}

function markConfirmedBatch(
  batches: SetupBatch[],
  updates: readonly { batchId: string, member: SetupMember, operationId: string }[],
): SetupBatch[] {
  let next = batches
  for (const u of updates)
    next = markConfirmed(next, u.batchId, u.member, u.operationId)
  return next
}

function pruneObsoleteOverrides(hosts: InspectSetupResponse[], overrides: Overrides): Overrides {
  const keys = Object.keys(overrides)
  if (!keys.length || !hosts.length)
    return overrides
  const rows = directFields(hosts, overrides)
  let changed = false
  const next: Record<string, boolean> = {}
  for (const key of keys) {
    if (rows.get(key)?.eligible.length)
      next[key] = overrides[key]!
    else
      changed = true
  }
  return changed ? next : overrides
}

export function DeveloperToolsControl() {
  const auth = useAuth()
  return <Show keyed when={auth.workerTrustScope()}>{scope => scope.userId && !scope.signal.aborted && <DeveloperToolsSession />}</Show>
}

function DeveloperToolsSession() {
  const [modal, setModal] = createSignal<ModalState>()
  const [destinations, setDestinations] = createSignal<SetupDestination[]>([])
  const [selection, setSelection] = createSignal<string[]>([])
  const [directOverrides, setDirectOverrides] = createSignal<Overrides>({})
  const [directDecisions, setDirectDecisions] = createSignal<ScopedDecisions>()
  const [draft, setDraft] = createSignal<ReviewDraft>()
  const [openTool, setOpenTool] = createSignal<SetupTool>()
  const [review, setReview] = createSignal<ReviewedDestination[]>([])
  const [results, setResults] = createSignal<MemberResult[]>([])
  const [history, setHistory] = createSignal<SetupBatch[]>([])
  const [unGrouped, setUngrouped] = createSignal<DestinationHistory[]>([])
  const [invalidHistory, setInvalidHistory] = createSignal<string[]>([])
  const [listingError, setListingError] = createSignal<string>()
  const [discovering, setDiscovering] = createSignal(false)
  const [historyError, setHistoryError] = createSignal('')
  const [error, setError] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [suggestionsBusy, setSuggestionsBusy] = createSignal(false)
  const [dialog, setDialog] = createSignal<RepairReview>()
  const [comparison, setComparison] = createSignal<BackupComparison>()
  const [parentBatch, setParentBatch] = createSignal<SetupMember[]>([])
  const [skipped, setSkipped] = createSignal<ReviewedDestination[]>([])

  const historyRows = createMemo(() => {
    const byRoute = new Map(unGrouped().map(h => [h.destination.route, h]))
    return history().map((b) => {
      const machines = b.destinations.map((member) => {
        const d = byRoute.get(member.workerId ?? 'desktop')
        const sameHost = d?.destination.inventory?.destinationId === member.destinationId
        return {
          label: (sameHost ? d?.destination.label : undefined) ?? member.workerId ?? 'This computer',
          summary: sameHost
            ? d?.summaries.get(member.operationId)
            : undefined,
        }
      })
      const created = machines.reduce((last, d) => {
        const timestamp = new Date(Number(d.summary?.createdUnixMillis ?? 0)).getTime()
        return Number.isFinite(timestamp)
          ? Math.max(last, timestamp)
          : last
      }, 0)
      return { batch: b, destinations: machines, created }
    }).sort((a, b) => b.created - a.created)
  })

  const selectedRoutes = () => {
    const current = draft()
    const m = modal()
    if (current?.kind === 'editable' && (m?.kind === 'uninstall' || m?.kind === 'review'))
      return current.selection
    return selection()
  }
  const pickerChoices = createMemo(() => setupPickerRoutes(destinations(), selection()))
  const active = createMemo(() => destinations().filter(d => selectedRoutes().includes(d.route)))
  const inventories = createMemo(() => active().flatMap(d => (d.inventory && !d.error
    ? [d.inventory]
    : [])))

  const mainActive = createMemo(() => destinations().filter(d => selection().includes(d.route)))
  const mainInventories = createMemo(() => mainActive().flatMap(d => (d.inventory && !d.error
    ? [d.inventory]
    : [])))

  const hasUnconfirmedForSelection = createMemo(() => {
    const selected = mainActive()
    if (!selected.length)
      return false
    const byDestinationId = new Map<string, SetupDestination[]>()
    for (const d of selected) {
      const id = d.inventory?.destinationId
      if (!id)
        continue
      const list = byDestinationId.get(id) ?? []
      list.push(d)
      byDestinationId.set(id, list)
    }
    if (!byDestinationId.size)
      return false
    return history().some(b => b.destinations.some((member) => {
      const candidates = byDestinationId.get(member.destinationId)
      if (!candidates)
        return false
      const matching = candidates.some(d => d.workerId === member.workerId
        && (!member.recoveryScopeId || d.inventory?.recoveryScopeId === member.recoveryScopeId))
      if (!matching)
        return false
      const confirmed = new Set(member.confirmedOperationIds)
      if (!confirmed.has(member.operationId))
        return true
      return (member.verificationOperationIds ?? []).some(id => !confirmed.has(id))
    }))
  })

  const hasObservedInterrupted = createMemo(() => {
    if (results().some(row => !hasFinished(row)))
      return true
    return unGrouped().some(h => [
      ...h.summaries.values(),
    ].some(s => s.outstandingItems > 0))
  })

  const hasHistoryAlert = createMemo(() =>
    invalidHistory().length > 0 || hasUnconfirmedForSelection() || hasObservedInterrupted())

  let controller = new AbortController()
  let discovery = new AbortController()
  let desktopInspectEpoch = 0
  let root!: HTMLDivElement
  let initialized = false

  onCleanup(() => {
    controller.abort()
    discovery.abort()
  })

  async function run(work: (signal: AbortSignal) => Promise<void>) {
    controller.abort()
    controller = new AbortController()
    const own = controller
    setBusy(true)
    setError('')
    try {
      const session = setupSession()
      const signal = AbortSignal.any([own.signal, session.signal])
      await work(signal)
      signal.throwIfAborted()
    }
    catch (err) {
      if (!own.signal.aborted)
        setError(formatErrorMessage(err))
    }
    finally {
      if (!own.signal.aborted)
        setBusy(false)
    }
  }

  async function confirmAdmissionAndSync(batchId: string, member: SetupMember, operationId: string) {
    await setupSession().confirmAdmission(batchId, member, operationId)
    setHistory(all => markConfirmed(all, batchId, member, operationId))
  }

  async function loadHistory() {
    try {
      const { batches, invalidBatchIds } = await setupSession().readHistory()
      setHistory(batches)
      setInvalidHistory(invalidBatchIds)
      setHistoryError('')
      return { batches, invalidBatchIds }
    }
    catch (err) {
      setHistoryError(`Setup history is unavailable. ${formatErrorMessage(err)}`)
      throw err
    }
  }

  function reconcileDirectState(ds: SetupDestination[], selectedIds: string[]) {
    const selectedDests = ds.filter(d => selectedIds.includes(d.route))
    const readyHosts = selectedDests.flatMap(d => (d.inventory && !d.error
      ? [d.inventory]
      : []))
    if (readyHosts.length > 0)
      setDirectOverrides(prev => pruneObsoleteOverrides(readyHosts, prev))
    setDirectDecisions((prev) => {
      if (!prev)
        return undefined
      const guarded = guardDecisionsForSelection(prev, selectedIds)
      if (!guarded)
        return undefined
      const host = selectedDests.find(d => d.route === guarded.scope.route)
      if (!host?.inventory || host.error || !matchesReviewScope(host, guarded.scope))
        return undefined
      return guarded
    })
  }

  async function refreshDestinations(signal: AbortSignal, progressive = false) {
    discovery.abort()
    discovery = new AbortController()
    const own = discovery
    const localEpoch = ++desktopInspectEpoch
    signal = AbortSignal.any([signal, own.signal])
    const publish = ({ destinations: ds, listingError: listErr }: Awaited<ReturnType<typeof inspectDestinations>>, complete = false) => {
      signal.throwIfAborted()
      let merged = ds
      batch(() => {
        setDestinations((prev) => {
          if (localEpoch !== desktopInspectEpoch) {
            const newerDesktop = prev.find(d => !d.workerId && d.inventory)
            if (newerDesktop) {
              merged = reconcileSetupRoutes(ds.map(d => (!d.workerId
                ? newerDesktop
                : d)))
            }
          }
          return merged
        })
        setListingError(listErr)
        let activeSelection = selection()
        if (!initialized && !activeSelection.length) {
          const initial = merged.find(d => !d.workerId && d.inventory) ?? (complete && merged.length === 1
            ? merged[0]
            : undefined)
          if (initial) {
            activeSelection = [initial.route]
            setSelection(activeSelection)
          }
          initialized = !!initial || complete
        }
        else if (complete && !listErr) {
          const availableRoutes = new Set(merged.map(d => d.route))
          const pruned = activeSelection.filter(route => availableRoutes.has(route))
          if (pruned.length !== activeSelection.length) {
            activeSelection = pruned.length === 0 && merged.length === 1
              ? [merged[0]!.route]
              : pruned
            setSelection(activeSelection)
          }
        }
        if (complete)
          reconcileDirectState(merged, activeSelection)
      })
    }
    try {
      const state = await inspectDestinations(signal, progressive ? publish : undefined)
      publish(state, true)
      return state.destinations
    }
    finally {
      if (!own.signal.aborted)
        setDiscovering(false)
    }
  }

  function status() {
    if (busy())
      return
    batch(() => {
      finishDraft()
      setDestinations(previous => previous.map(({ inventory: _inventory, error: _error, ...route }) => route))
      setDiscovering(true)
      setOpenTool(undefined)
      setParentBatch([])
      setSkipped([])
      setResults([])
      setModal(undefined)
      setError('')
      setComparison(undefined)
    })
    const { signal } = setupSession()
    void refreshDestinations(signal, true).catch((err) => {
      if (!signal.aborted && !(err instanceof DOMException && err.name === 'AbortError'))
        setError(formatErrorMessage(err))
    })
    void loadHistory().catch(() => {})
  }

  onMount(status)

  function returnFrom(view: ReturnView, trigger: HTMLElement): ReviewReturn {
    return {
      view,
      selection: selection(),
      trigger,
    }
  }

  function editableDraft() {
    const current = draft()
    if (current?.kind !== 'editable')
      throw new Error('Developer tools choices require an editable draft.')
    return current
  }

  function finishDraft() {
    const current = draft()
    if (current) {
      setSelection(current.kind === 'exact' && current.returnTo.view === 'results'
        ? [current.reviewed.destination.route]
        : selectedRoutes())
    }
    setDraft(undefined)
  }

  function restoreFocus(previous: HTMLElement) {
    const key = previous.dataset.setupEntry
    const trigger = key
      ? Array.from(root.querySelectorAll<HTMLElement>('[data-setup-entry]')).find(el => el.dataset.setupEntry === key)
      : (root.contains(previous)
          ? previous
          : undefined)
    for (let ancestor = trigger?.parentElement; ancestor && ancestor !== root; ancestor = ancestor.parentElement) {
      if (ancestor instanceof HTMLDetailsElement)
        ancestor.open = true
    }
    trigger?.focus()
  }

  function closeModalToReturn(): boolean | void {
    const current = draft()
    if (!current) {
      batch(() => {
        setModal(undefined)
        setError('')
      })
      return
    }
    if (current.kind === 'direct') {
      batch(() => {
        setDraft(undefined)
        setModal(undefined)
        setError('')
      })
      queueMicrotask(() => root.querySelector<HTMLElement>('[data-setup-entry="review-changes"]')?.focus())
      return
    }
    const returnTo = current.returnTo
    const stayOpenInResults = returnTo.view === 'results'
    batch(() => {
      setSelection(returnTo.selection)
      setDraft(undefined)
      setModal(stayOpenInResults
        ? { kind: 'results' }
        : undefined)
      setError('')
    })
    queueMicrotask(() => restoreFocus(returnTo.trigger))
    if (stayOpenInResults)
      return false
  }

  function editSelection() {
    const current = draft()
    if (current?.kind === 'editable' && isUninstallMode(current.mode)) {
      batch(() => {
        setError('')
        setModal({ kind: 'uninstall' })
      })
      queueMicrotask(() => root.querySelector<HTMLElement>('[data-setup-entry="review-uninstall"]')?.focus())
      return
    }
    if (current?.kind === 'editable' && current.mode === SetupMode.CONFIGURE && current.decisions?.predecessors.length) {
      batch(() => {
        setSelection(current.selection)
        setDirectDecisions(current.decisions)
        setDraft(undefined)
        setModal(undefined)
        setError('')
      })
      queueMicrotask(() => root.querySelector<HTMLElement>('[data-setup-entry="review-changes"]')?.focus())
      return
    }
    closeModalToReturn()
  }

  function changeSelection(ids: string[]) {
    initialized = true
    batch(() => {
      if (modal()?.kind === 'uninstall' && draft()?.kind === 'editable') {
        const current = editableDraft()
        setDraft({
          ...current,
          selection: ids,
          decisions: guardDecisionsForSelection(current.decisions, ids),
        })
      }
      else {
        setSelection(ids)
        setDirectDecisions(prev => guardDecisionsForSelection(prev, ids))
      }
      setError('')
    })
  }

  function changeDirectOverrides(next: Overrides) {
    batch(() => {
      setDirectOverrides(next)
      const decisions = directDecisions()
      const host = decisions && mainActive().find(d => matchesReviewScope(d, decisions.scope))?.inventory
      if (decisions && host) {
        setDirectDecisions(retainDecisions(decisions, host, next, selection().length === 1, selectedDirectResourceRevisions))
      }
    })
  }

  function discardDirect() {
    batch(() => {
      setDirectOverrides({})
      setDirectDecisions(undefined)
      setError('')
    })
  }

  function changeUninstallOverrides(overrides: Overrides) {
    const current = editableDraft()
    const decisions = current.decisions
    const host = decisions && active().find(d => matchesReviewScope(d, decisions.scope))?.inventory
    setDraft({
      ...current,
      overrides,
      decisions: decisions && host
        ? retainDecisions(decisions, host, {
            ...current.task,
            ...overrides,
          }, current.selection.length === 1)
        : decisions,
    })
  }

  async function checkAdmissions(ds: SetupDestination[], signal: AbortSignal, write = false) {
    const session = setupSession()
    let batches = write
      ? await session.history()
      : (await loadHistory()).batches
    const available = destinations()
    const pending = new Set<string>()
    const confirmedUpdates: { batchId: string, member: SetupMember, operationId: string }[] = []
    await visitSetupDestinations(ds, async (d) => {
      for (const b of batches) {
        for (const member of b.destinations) {
          if (d.inventory?.destinationId !== member.destinationId)
            continue
          const confirmed = new Set(member.confirmedOperationIds)
          const unconfirmed = [
            member.operationId,
            ...(member.verificationOperationIds ?? []),
          ].filter(id => !confirmed.has(id))
          for (const operationId of unconfirmed) {
            if (!await admissionConfirmed(member, operationId, available, signal)) {
              // An inaccessible namespace must keep its old UUID. It can
              // only hold up dispatch on the same route and recovery scope.
              if (d.workerId === member.workerId && (!member.recoveryScopeId || d.inventory.recoveryScopeId === member.recoveryScopeId))
                pending.add(d.route)
              continue
            }
            await setupSession().confirmAdmission(b.batchId, member, operationId)
            confirmedUpdates.push({ batchId: b.batchId, member, operationId })
            batches = markConfirmed(batches, b.batchId, member, operationId)
          }
        }
      }
    })
    signal.throwIfAborted()
    if (confirmedUpdates.length)
      setHistory(all => markConfirmedBatch(all, confirmedUpdates))
    return { batches, pending }
  }

  async function previewRows(ds: SetupDestination[], intentFor: (host: SetupDestination) => SetupIntent, signal: AbortSignal) {
    const { pending } = await checkAdmissions(ds, signal).catch((err) => {
      signal.throwIfAborted()
      if (!historyError())
        throw err
      return {
        pending: new Set<string>(),
      }
    })
    const rows = await visitSetupDestinations(ds, async (d): Promise<ReviewedDestination> => {
      let intent: SetupIntent | undefined
      try {
        if (d.inventory)
          intent = intentFor(d)
        if (pending.has(d.route))
          throw new Error('A previous operation is awaiting confirmation. Open Setup history to check admission before reviewing another change.')
        if (!d.inventory || d.error)
          throw new Error(d.error ?? 'Offline · excluded from Apply.')
        if (ds.some(other => other.route !== d.route && other.inventory?.destinationId === d.inventory!.destinationId))
          throw new Error('These routes reach the same installation and account. Select one route.')
        if (!intent)
          throw new Error('Refresh this destination before continuing.')
        const preview = await setupClient(d.workerId).previewSetup({ intent }, { signal })
        if (preview.destinationId !== intent.destinationId || !preview.recoveryScopeId || preview.recoveryScopeId !== d.inventory.recoveryScopeId)
          throw new Error('The preview belongs to another destination.')
        return { destination: d, intent, preview }
      }
      catch (err) {
        signal.throwIfAborted()
        return {
          destination: d,
          ...(intent
            ? { intent }
            : {}),
          error: formatErrorMessage(err),
        }
      }
    })
    signal.throwIfAborted()
    return rows
  }

  async function previewDraft(next: ReviewDraft, ds: SetupDestination[], intentFor: (host: SetupDestination) => SetupIntent, signal: AbortSignal) {
    const rows = await previewRows(ds, intentFor, signal)
    signal.throwIfAborted()
    batch(() => {
      setDraft(next)
      setReview(rows)
      setModal({ kind: 'review' })
    })
  }

  type ReviewedSetting = Partial<Pick<MessageInitShape<typeof SetupIntentSchema>, 'setSuggestions' | 'changes' | 'predecessors'>>

  function previewExactDraft(next: ExactReviewDraft, signal: AbortSignal) {
    return previewDraft(next, [next.reviewed.destination], () => next.reviewed.intent, signal)
  }

  function previewIntent(reviewed: ReviewedIntent, returnTo: ReviewReturn, signal: AbortSignal) {
    return previewExactDraft({ kind: 'exact', returnTo, reviewed }, signal)
  }

  function previewSetting(d: SetupDestination, setting: ReviewedSetting, returnTo: ReviewReturn, signal: AbortSignal, mode = SetupMode.CONFIGURE) {
    return previewIntent({
      destination: d,
      intent: create(SetupIntentSchema, { destinationId: d.inventory!.destinationId, mode, ...setting }),
    }, returnTo, signal)
  }

  async function refreshProtectedDestination(destination: SetupDestination, scope: ReviewScope, signal: AbortSignal): Promise<SetupDestination> {
    try {
      const inventory = await setupClient(destination.workerId).inspectSetup({}, { signal })
      signal.throwIfAborted()
      const refreshed = { ...destination, inventory }
      if (!matchesReviewScope(refreshed, scope) || inventory.account !== destination.inventory?.account
        || (destination.workerId && inventory.workerId !== destination.workerId)) {
        throw new Error('The reviewed destination changed. Refresh its status before continuing.')
      }
      setDestinations(all => all.map(d => (d === destination
        ? refreshed
        : d)))
      return refreshed
    }
    catch (err) {
      signal.throwIfAborted()
      return {
        ...destination,
        inventory: undefined,
        error: formatErrorMessage(err),
      }
    }
  }

  function resolveDraftDecisions(
    original: ScopedDecisions | undefined,
    hosts: SetupDestination[],
    values: Overrides,
    singleDestination: boolean,
    filesFor: (host: InspectSetupResponse, overrides: Overrides) => Map<string, string>,
  ): ScopedDecisions | undefined {
    if (!original)
      return undefined
    const destination = hosts.find(d => matchesReviewScope(d, original.scope))
    return destination?.inventory && !destination.error
      ? retainDecisions(original, destination.inventory, values, singleDestination, filesFor)
      : keepOnly(original)
  }

  function scopedForDestination(decisions: ScopedDecisions | undefined, d: SetupDestination): ScopedDecisions | undefined {
    const scoped = decisions?.scope.route === d.route
      ? decisions
      : undefined
    if (scoped && !matchesReviewScope(d, scoped.scope))
      throw new Error('Reconnect the reviewed destination before continuing.')
    return scoped
  }

  function runWithProtectedRefresh(
    hosts: SetupDestination[],
    draftToPreview: DirectReviewDraft | EditableReviewDraft,
  ) {
    const scope = draftToPreview.selection.length === 1 && draftToPreview.decisions?.protectedFiles
      ? draftToPreview.decisions.scope
      : undefined
    const destination = scope && hosts.find(d => matchesReviewScope(d, scope) && !d.error)
    const dispatch = (effectiveHosts: SetupDestination[], signal: AbortSignal) => (
      draftToPreview.kind === 'direct'
        ? previewDirectDraft(draftToPreview, effectiveHosts, signal)
        : previewEditableDraft(draftToPreview, effectiveHosts, signal)
    )
    if (!scope || !destination) {
      void run(signal => dispatch(hosts, signal))
      return
    }
    void run(async (signal) => {
      const refreshed = await refreshProtectedDestination(destination, scope, signal)
      return dispatch([refreshed], signal)
    })
  }

  function previewEditableDraft(current: EditableReviewDraft, hosts: SetupDestination[], signal: AbortSignal) {
    const values = {
      ...current.task,
      ...current.overrides,
    }
    const decisions = resolveDraftDecisions(current.decisions, hosts, values, current.selection.length === 1, selectedResourceRevisions)
    const next: EditableReviewDraft = { ...current, decisions }
    return previewDraft(next, hosts, (d) => {
      const scoped = scopedForDestination(decisions, d)
      return projectChoices(d.inventory!, values, current.mode, scoped?.repairs, scoped?.predecessors)
    }, signal)
  }

  function previewDirectDraft(current: DirectReviewDraft, hosts: SetupDestination[], signal: AbortSignal) {
    const decisions = resolveDraftDecisions(current.decisions, hosts, current.overrides, current.selection.length === 1, selectedDirectResourceRevisions)
    if (decisions !== current.decisions)
      setDirectDecisions(decisions)
    const next: DirectReviewDraft = { ...current, decisions }
    return previewDraft(next, hosts, (d) => {
      const scoped = scopedForDestination(decisions, d)
      return projectDirectEdit(d.inventory!, current.overrides, scoped?.repairs, scoped?.predecessors)
    }, signal)
  }

  function reviewDirect(trigger: HTMLButtonElement) {
    setParentBatch([])
    const current: DirectReviewDraft = {
      kind: 'direct',
      returnTo: returnFrom('status', trigger),
      selection: selection(),
      overrides: directOverrides(),
      decisions: directDecisions(),
    }
    runWithProtectedRefresh(mainActive(), current)
  }

  function reviewRecommended(task: Overrides, trigger: HTMLButtonElement) {
    setParentBatch([])
    const returnTo = returnFrom('status', trigger)
    const next: EditableReviewDraft = {
      kind: 'editable',
      returnTo,
      selection: returnTo.selection,
      mode: SetupMode.CONFIGURE,
      task,
      overrides: {},
    }
    void run(signal => previewEditableDraft(next, mainActive(), signal))
  }

  function reviewToolAction(d: SetupDestination, tool: SetupTool, trigger: HTMLButtonElement, overrides: Overrides = {}) {
    setParentBatch([])
    const returnTo = returnFrom('status', trigger)
    const next: EditableReviewDraft = {
      kind: 'editable',
      returnTo,
      selection: [d.route],
      mode: SetupMode.CONFIGURE,
      task: {
        ...initialTask([d.inventory!], tool),
        ...overrides,
      },
      overrides: {},
    }
    void run(signal => previewEditableDraft(next, [d], signal))
  }

  function openUninstall(
    tool: SetupTool,
    mode: SetupMode,
    trigger: HTMLButtonElement,
    destination?: SetupDestination,
    predecessors: SetupPredecessor[] = [],
    returnTo: ReviewReturn = returnFrom('status', trigger),
  ) {
    batch(() => {
      setError('')
      if (returnTo.view === 'status')
        setParentBatch([])
      setDraft({
        kind: 'editable',
        returnTo,
        selection: destination
          ? [destination.route]
          : returnTo.selection,
        mode,
        task: initialTask(destination
          ? [destination.inventory!]
          : mainInventories(), tool),
        overrides: {},
        ...(destination && predecessors.length
          ? {
              decisions: {
                scope: reviewScope(destination),
                repairs: [],
                predecessors,
              },
            }
          : {}),
      })
      setModal({ kind: 'uninstall' })
    })
  }

  function previewUninstall() {
    runWithProtectedRefresh(active(), editableDraft())
  }

  async function rememberObservedAdmissions(rows: MemberResult[]) {
    const confirmedUpdates: { batchId: string, member: SetupMember, operationId: string }[] = []
    for (const b of history()) {
      for (const member of b.destinations) {
        const confirmed = new Set(member.confirmedOperationIds)
        for (const row of rows) {
          if (row.member.destinationId !== member.destinationId || row.member.workerId !== member.workerId
            || row.member.recoveryScopeId !== member.recoveryScopeId || !row.receipt) {
            continue
          }
          const id = row.member.operationId
          if (confirmed.has(id))
            continue
          const parentId = row.parentReceipt?.operationId === member.operationId
            ? row.parentReceipt.verificationParentOperationId ?? member.operationId
            : member.operationId
          const linked = member.verificationOperationIds?.includes(id)
            && (row.receipt.state === SetupRunState.RETIRED || row.receipt.verificationParentOperationId === parentId)
          if (id === member.operationId || linked) {
            await setupSession().confirmAdmission(b.batchId, member, id)
            confirmed.add(id)
            confirmedUpdates.push({ batchId: b.batchId, member, operationId: id })
          }
        }
      }
    }
    if (confirmedUpdates.length)
      setHistory(all => markConfirmedBatch(all, confirmedUpdates))
  }

  async function showMembers(members: SetupMember[], signal: AbortSignal, ds = destinations()) {
    const rows = await visitSetupDestinations(members, m => readMember(m, ds, signal))
    signal.throwIfAborted()
    await rememberObservedAdmissions(rows.flatMap(row => [
      row,
      ...(row.verifications ?? []),
    ]))
    signal.throwIfAborted()
    batch(() => {
      setResults(rows)
      setModal({ kind: 'results' })
    })
  }

  async function runSetupMutation(member: SetupMember, signal: AbortSignal, send: () => Promise<{ receipt?: SetupReceipt | undefined }>) {
    const session = setupSession()
    session.check()
    signal.throwIfAborted()
    let response
    try {
      response = await send()
    }
    catch (err) {
      session.check()
      signal.throwIfAborted()
      if (!member.workerId || !(err instanceof ChannelError) || !err.replyLost)
        throw err
      const destination = matchingDestination(member, destinations())
      if (!destination?.online)
        throw err
      const observed = await readOperation(member, [destination], signal, { retryUnavailable: false })
      session.check()
      signal.throwIfAborted()
      if (!observed.receipt) {
        return {
          observed: { ...observed, error: `The latest setup result is unconfirmed. ${observed.error ?? formatErrorMessage(err)}` },
        }
      }
      return { receipt: observed.receipt, observed }
    }
    session.check()
    signal.throwIfAborted()
    return {
      receipt: checkedReceipt(member, response.receipt),
    }
  }

  function currentDesktopSuggestions(): SetupSuggestion | undefined {
    return destinations().find(d => !d.workerId)?.inventory?.suggestions
  }

  async function applyReviewedMembers(
    rows: readonly ReviewedDestination[],
    batches: SetupBatch[],
    signal: AbortSignal,
    onRemember?: () => void,
  ): Promise<MemberResult[]> {
    const session = setupSession()
    const members = rows.map(r => memberFor(r.destination, randomUUID(), r.preview!.recoveryScopeId))
    const requests = rows.map((r, i) => reviewedRequest(r.intent!, r.preview!, members[i]!.operationId))
    const savedBatch = await session.remember(members, batches)
    signal.throwIfAborted()
    setHistory(all => [...all, savedBatch])
    onRemember?.()
    const replies = await visitSetupDestinations(rows.map((r, i) => ({ r, i })), async ({ r, i }): Promise<MemberResult> => {
      const member = members[i]!
      try {
        session.check()
        signal.throwIfAborted()
        const { receipt, observed } = await runSetupMutation(member, signal, () => setupClient(member.workerId).applySetup(requests[i]!, { signal }))
        if (!receipt)
          return observed
        await confirmAdmissionAndSync(savedBatch.batchId, member, member.operationId)
        return { member, label: r.destination.label, receipt }
      }
      catch (err) {
        return {
          member,
          label: r.destination.label,
          error: formatErrorMessage(err),
        }
      }
    })
    session.check()
    signal.throwIfAborted()
    return replies
  }

  function toggleSuggestions(d: SetupDestination, value: SetupSuggestion, input: HTMLInputElement) {
    if (busy() || suggestionsBusy()) {
      input.checked = currentDesktopSuggestions() === SetupSuggestion.AVAILABLE
      return
    }
    void run(async (signal) => {
      setSuggestionsBusy(true)
      try {
        const { pending } = await checkAdmissions([d], signal).catch((err) => {
          signal.throwIfAborted()
          if (!historyError())
            throw err
          return {
            batches: [] as SetupBatch[],
            pending: new Set<string>(),
          }
        })
        if (pending.has(d.route))
          throw new Error('A previous operation is awaiting confirmation. Open Setup history to check admission before changing this setting.')
        const intent = create(SetupIntentSchema, {
          destinationId: d.inventory!.destinationId,
          mode: SetupMode.CONFIGURE,
          setSuggestions: value,
        })
        const preview = await setupClient(d.workerId).previewSetup({ intent }, { signal })
        signal.throwIfAborted()
        if (preview.destinationId !== intent.destinationId || !preview.recoveryScopeId || preview.recoveryScopeId !== d.inventory!.recoveryScopeId)
          throw new Error('The preview belongs to another destination.')

        const actionable = preview.changes.filter(c => c.actionable)
        const directSafe = !invalidHistory().length
          && !historyError()
          && !!preview.reviewDigest
          && actionable.length > 0
          && preview.changes.every(c => c.actionable && c.action === SetupAction.SUGGESTIONS)
          && !preview.notes.length

        if (!directSafe) {
          const exactDraft: ExactReviewDraft = {
            kind: 'exact',
            returnTo: returnFrom('status', input),
            reviewed: { destination: d, intent },
          }
          batch(() => {
            setDraft(exactDraft)
            setReview([
              { destination: d, intent, preview },
            ])
            setModal({ kind: 'review' })
          })
          return
        }

        const batches = await setupSession().history()
        signal.throwIfAborted()
        const [row] = await applyReviewedMembers([
          { destination: d, intent, preview },
        ], batches, signal)
        if (!row || !row.receipt || row.error || !hasFinished(row)) {
          batch(() => {
            setSkipped([])
            setParentBatch([])
            setComparison(undefined)
            setResults(row
              ? [row]
              : [])
            setModal({ kind: 'results' })
          })
          return
        }
        const epoch = ++desktopInspectEpoch
        const inventory = await setupClient(d.workerId).inspectSetup({}, { signal })
        signal.throwIfAborted()
        if (epoch !== desktopInspectEpoch)
          return
        setDestinations(all => reconcileSetupRoutes(all.map((dest) => {
          if (dest.route !== d.route)
            return dest
          const { error: _error, ...rest } = dest
          return { ...rest, inventory }
        })))
      }
      finally {
        setSuggestionsBusy(false)
        input.checked = currentDesktopSuggestions() === SetupSuggestion.AVAILABLE
      }
    })
  }

  function apply() {
    const approved = review().filter(r => r.preview?.changes.some(c => c.actionable))
    if (busy() || !approved.length)
      return
    void run(async (signal) => {
      const { batches, pending } = await checkAdmissions(approved.map(r => r.destination), signal, true)
      const rows = approved.filter(r => !pending.has(r.destination.route))
      const excluded = review().filter(r => !rows.includes(r)).map(r => (pending.has(r.destination.route)
        ? { ...r, error: 'Resolve the previous operation before starting another.' }
        : r))
      if (!rows.length)
        throw new Error('Resolve the previous operations in Setup history before applying this review.')
      const replies = await applyReviewedMembers(rows, batches, signal, () => setSkipped(excluded))
      batch(() => {
        setDirectOverrides({})
        setDirectDecisions(undefined)
        finishDraft()
        setResults(replies)
        setModal({ kind: 'results' })
      })
    })
  }

  function openMembers(members: SetupMember[]) {
    if (busy())
      return
    setParentBatch([])
    setSkipped([])
    setComparison(undefined)
    void run(signal => showMembers(members, signal))
  }

  function earlier() {
    if (busy())
      return
    batch(() => {
      finishDraft()
      setModal({ kind: 'history' })
      setComparison(undefined)
    })
    void run(async (signal) => {
      const ds = await refreshDestinations(signal)
      const { batches } = await loadHistory()
      const items = await discoverHistory(ds, batches, signal)
      signal.throwIfAborted()
      setUngrouped(items)
    })
  }

  function openExactRepair(d: SetupDestination, resource: SetupResource, returnTo: ReviewReturn, intent = create(SetupIntentSchema, {
    destinationId: d.inventory!.destinationId,
    mode: SetupMode.CONFIGURE,
  })) {
    if (returnTo.view === 'status')
      setParentBatch([])
    const reviewed = { destination: d, intent }
    setDialog({
      draft: { kind: 'exact', reviewed, returnTo },
      reviewed,
      resource,
      trigger: returnTo.trigger,
    })
  }

  function repairReview(d: SetupDestination, resource: SetupResource, intent: SetupIntent, trigger: HTMLButtonElement) {
    const current = draft()!
    const reviewed = current.kind === 'exact'
      ? current.reviewed
      : { destination: d, intent }
    setDialog({
      draft: current,
      reviewed,
      resource,
      trigger,
    })
  }

  function closeDialog() {
    const trigger = dialog()?.trigger
    setDialog(undefined)
    if (trigger)
      queueMicrotask(() => restoreFocus(trigger))
  }

  function decide(decision: SetupEditDecision) {
    const current = dialog()!
    closeDialog()
    const { destination, intent } = current.reviewed
    const { id, revision } = current.resource
    const repair = create(SetupRepairSchema, { decision, resourceId: id, revision })
    const nextIntent = create(SetupIntentSchema, {
      ...intent,
      repairs: [
        ...intent.repairs.filter(item => item.resourceId !== id),
        repair,
      ],
    })
    if (current.draft.kind === 'exact') {
      const next: ExactReviewDraft = {
        ...current.draft,
        reviewed: { destination, intent: nextIntent },
      }
      void run(signal => previewExactDraft(next, signal))
      return
    }
    function buildScopedDecisions(
      overrides: Overrides,
      filesFor: (host: InspectSetupResponse, ov: Overrides) => Map<string, string>,
    ): ScopedDecisions {
      return {
        scope: reviewScope(destination),
        repairs: nextIntent.repairs,
        predecessors: nextIntent.predecessors,
        protectedFiles: nextIntent.repairs.some(r => r.decision === SetupEditDecision.BACK_UP_AND_REPLACE)
          ? filesFor(destination.inventory!, overrides)
          : undefined,
      }
    }
    if (current.draft.kind === 'direct') {
      const nextDecisions = buildScopedDecisions(current.draft.overrides, selectedDirectResourceRevisions)
      setDirectDecisions(nextDecisions)
      const next: DirectReviewDraft = { ...current.draft, decisions: nextDecisions }
      void run(signal => previewDraft(next, [destination], () => nextIntent, signal))
      return
    }
    const next: EditableReviewDraft = {
      ...current.draft,
      decisions: buildScopedDecisions({
        ...current.draft.task,
        ...current.draft.overrides,
      }, selectedResourceRevisions),
    }
    void run(signal => previewDraft(next, [destination], () => nextIntent, signal))
  }

  async function verify(d: SetupDestination, id: string, revision: string, source: MemberResult | undefined, signal: AbortSignal) {
    if (!source)
      setSkipped([])
    const session = setupSession()
    const { batches, pending } = await checkAdmissions([d], signal, true)
    if (pending.has(d.route))
      throw new Error('Resolve the previous operation before starting verification.')
    const member = memberFor(d, randomUUID(), source?.member.recoveryScopeId)
    const sourceReceipt = source?.receipt
    const original = sourceReceipt?.verificationParentOperationId ?? source?.member.operationId ?? ''
    const parent = source
      ? memberFor(d, original || source.member.operationId, source.member.recoveryScopeId)
      : undefined
    if (parent && original) {
      const current = await readOperation(parent, [d], signal)
      if (!current.receipt)
        throw new Error(current.error ?? 'The original setup result is unavailable.')
      if (settledVerification(current.receipt, id, revision)) {
        await showMembers(results().map(row => row.member), signal)
        return
      }
    }
    const group = parent && batches.find(b => b.destinations.some(m => m.operationId === parent.operationId && m.workerId === parent.workerId && m.destinationId === parent.destinationId && m.recoveryScopeId === parent.recoveryScopeId))
    const saved = group && parent
      ? await session.linkVerification(group.batchId, parent, member.operationId, batches)
      : await session.remember(parent
          ? [
              {
                ...parent,
                confirmedOperationIds: [parent.operationId],
                verificationOperationIds: [member.operationId],
              },
            ]
          : [member], batches)
    setHistory([
      ...batches.filter(b => b.batchId !== saved.batchId),
      saved,
    ])
    try {
      session.check()
      signal.throwIfAborted()
      const reply = await setupClient(d.workerId).verifySetup({
        destinationId: member.destinationId,
        operationId: member.operationId,
        resourceId: id,
        resourceRevision: revision,
        parentOperationId: original,
        recoveryScopeId: member.recoveryScopeId,
      }, { signal })
      if (checkedReceipt(member, reply.receipt).verificationParentOperationId !== original)
        throw new Error('The destination returned a verification for another operation.')
      await confirmAdmissionAndSync(saved.batchId, parent ?? member, member.operationId)
    }
    finally {
      signal.throwIfAborted()
      await showMembers(saved.destinations, signal)
    }
  }

  function recover(result: MemberResult, item: SetupResultItem | undefined, trigger: HTMLButtonElement) {
    const returnTo = returnFrom('results', trigger)
    setParentBatch(results().map(r => r.member))
    void run(async (signal) => {
      const ds = await refreshDestinations(signal)
      const d = matchingDestination(result.member, ds)
      if (!d)
        throw new Error('Reconnect the reviewed destination before continuing.')
      const parent = result.receipt!
      if (item?.nextAction === SetupRecovery.REINSPECT) {
        batch(() => {
          setSelection([d.route])
          setOpenTool(item.key?.option.case === 'cliDirectory'
            ? SetupTool.COMMANDS
            : verificationReceipt(parent) || item.action === SetupAction.VERIFY_SHELL
              ? SetupTool.COMPLETION
              : undefined)
          setModal(undefined)
        })
        return
      }
      const rpc = setupClient(d.workerId)
      if ((!item || item.nextAction === SetupRecovery.RESUME) && !verificationReceipt(parent)) {
        setupSession().check()
        signal.throwIfAborted()
        const { observed } = await runSetupMutation(result.member, signal, () => rpc.resumeSetup(result.member, { signal }))
        if (observed) {
          // Only this destination lost its reply. Keep the other batch rows and
          // their verification attempts as they were when the user chose Resume.
          if (observed.receipt)
            await rememberObservedAdmissions([observed])
          signal.throwIfAborted()
          setResults(rows => rows.map(row => (row.member === result.member
            ? {
                ...row,
                ...observed,
              }
            : row)))
        }
        else {
          await showMembers(results().map(r => r.member), signal, ds)
        }
      }
      else if (item && (verificationReceipt(parent) || item.action === SetupAction.VERIFY_SHELL || item.nextAction === SetupRecovery.VERIFY || item.nextAction === SetupRecovery.MANUAL_LINK)) {
        await verify(d, item.resourceId, item.expectedRevision, result, signal)
      }
      else if (item) {
        const resource = d.inventory!.resources.find(r => r.id === item.resourceId)
        const pred = create(SetupPredecessorSchema, { operationId: parent.operationId, unitId: item.unitId, journalRevision: parent.journalRevision })
        const uninstall = isUninstallMode(parent.requestedMode)
        const skillUnitRecovery = item.recoveryMode === SetupMode.RECOVER_SKILL_UNIT
        if (item.nextAction === SetupRecovery.REVIEW_MARKER
          || (item.canSupersede && item.nextAction === SetupRecovery.REVIEW_AGAIN && (uninstall || skillUnitRecovery))) {
          if (!item.canSupersede)
            throw new Error('Refresh results to find the current operation holding this change.')
          const targetMode = item.recoveryMode
            || (uninstall
              ? parent.requestedMode
              : SetupMode.CONFIGURE)
          await previewSetting(d, {
            predecessors: [pred],
          }, returnTo, signal, targetMode)
          return
        }
        if (item.setSuggestions !== SetupSuggestion.UNSPECIFIED) {
          await previewSetting(d, {
            setSuggestions: item.setSuggestions,
            predecessors: item.canSupersede
              ? [pred]
              : [],
          }, returnTo, signal)
          return
        }
        if (item.startupUpdates !== undefined) {
          await previewSetting(d, {
            changes: [
              {
                key: {
                  option: { case: 'startupUpdates', value: {} },
                },
                selected: item.startupUpdates,
              },
            ],
            predecessors: item.canSupersede
              ? [pred]
              : [],
          }, returnTo, signal)
          return
        }
        const tool = uninstall
          ? (parent.requestedMode === SetupMode.UNINSTALL_SKILLS
              ? SetupTool.SKILLS
              : SetupTool.COMPLETION)
          : optionCaseToTool(item.key?.option.case)
        const mode = item.recoveryMode
          || (uninstall || parent.requestedMode === SetupMode.RECOVER_SKILL_UNIT
            ? parent.requestedMode
            : SetupMode.CONFIGURE)
        const predecessors = item.canSupersede
          ? [pred]
          : []
        if (item.nextAction === SetupRecovery.REVIEW_EDIT && resource) {
          openExactRepair(d, resource, returnTo, create(SetupIntentSchema, {
            destinationId: d.inventory!.destinationId,
            mode,
            predecessors,
          }))
        }
        else if (item.nextAction === SetupRecovery.RECONNECT || item.nextAction === SetupRecovery.RESOLVE_PROFILE) {
          batch(() => {
            setSelection([d.route])
            setOpenTool(item.nextAction === SetupRecovery.RESOLVE_PROFILE
              ? SetupTool.COMPLETION
              : undefined)
            setModal(undefined)
          })
        }
        else if (uninstall) {
          openUninstall(tool, mode, trigger, d, predecessors, returnTo)
        }
        else {
          const next: EditableReviewDraft = {
            kind: 'editable',
            returnTo,
            selection: [d.route],
            mode: SetupMode.CONFIGURE,
            task: initialTask([d.inventory!], tool),
            overrides: {},
            ...(predecessors.length
              ? {
                  decisions: {
                    scope: reviewScope(d),
                    repairs: [],
                    predecessors,
                  },
                }
              : {}),
          }
          await previewEditableDraft(next, [d], signal)
        }
      }
    })
  }

  const reviewEditLabel = () => {
    const current = draft()
    if (current?.kind === 'direct')
      return 'Edit selection'
    if (current?.kind === 'editable' && (isUninstallMode(current.mode) || !!current.decisions?.predecessors.length))
      return 'Edit selection'
    return 'Back'
  }

  const uninstallStep = createMemo(() => {
    const current = draft()
    if (current?.kind !== 'editable')
      return undefined
    return {
      mode: current.mode,
      task: current.task,
      hosts: inventories(),
      overrides: current.overrides,
      onChangeOverrides: changeUninstallOverrides,
      onPreview: previewUninstall,
    }
  })

  const actionModalStep = (): ActionModalStep | undefined => {
    const kind = modal()?.kind
    return kind === 'history'
      ? undefined
      : kind
  }

  const backToBatchHandler = () => {
    if (parentBatch().length && !parentBatch().every(m => results().some(r => r.member.operationId === m.operationId)))
      return () => openMembers(parentBatch())
    return undefined
  }

  return (
    <div ref={root} class={styles.panel} data-testid="developer-tools">
      <Show when={!modal()}>
        <SetupErrorAlert historyError={historyError()} error={error()} />
        <Show when={listingError()}>
          {message => (
            <Alert variant="warning">
              {`Worker list unavailable. ${message()}`}
            </Alert>
          )}
        </Show>
        <Show when={hasHistoryAlert() && !historyError()}>
          <Alert variant="warning">
            <div class={styles.rowBetween}>
              <span>
                {invalidHistory().length > 0
                  ? 'Setup history contains invalid batches. Open Setup history to see the saved IDs.'
                  : 'A setup operation needs follow-up or confirmation.'}
              </span>
              <button type="button" class="outline" disabled={busy()} onClick={earlier}>
                Open setup history
              </button>
            </div>
          </Alert>
        </Show>
      </Show>

      <DestinationPicker
        disabled={busy()}
        discovering={discovering()}
        hasHistoryAlert={hasHistoryAlert()}
        choices={pickerChoices()}
        selected={selection()}
        onChange={changeSelection}
        onRefresh={status}
        onHistory={earlier}
      />

      <SetupStatus
        selected={mainActive()}
        overrides={directOverrides()}
        hasScopedDecisions={!!(directDecisions()?.repairs.length || directDecisions()?.predecessors.length)}
        openTool={openTool()}
        discovering={discovering()}
        busy={busy()}
        suggestionsBusy={suggestionsBusy()}
        backToBatch={parentBatch().length
          ? () => openMembers(parentBatch())
          : undefined}
        onChangeOverrides={changeDirectOverrides}
        onDiscard={discardDirect}
        onReviewDirect={reviewDirect}
        onReviewRecommended={reviewRecommended}
        onToolAction={reviewToolAction}
        onUninstall={openUninstall}
        onRepair={(d, r, trigger) => openExactRepair(d, r, returnFrom('status', trigger))}
        onVerify={(d, r) => void run(signal => verify(d, r.id, r.revision, undefined, signal))}
        onToggleSuggestions={toggleSuggestions}
      />

      <Show when={actionModalStep()}>
        {step => (
          <SetupActionDialog
            step={step()}
            busy={busy()}
            error={error()}
            historyError={historyError()}
            hasInvalidHistory={invalidHistory().length > 0}
            onClose={() => {
              if (step() === 'results') {
                status()
                return
              }
              return closeModalToReturn()
            }}
            uninstall={uninstallStep()}
            reviewRows={review()}
            allowApply={!invalidHistory().length && !historyError()}
            reviewEditLabel={reviewEditLabel()}
            onReviewEdit={editSelection}
            onReviewApply={apply}
            onReviewRepair={selectedRoutes().length === 1 || draft()?.kind === 'exact'
              ? repairReview
              : undefined}
            onReviewInspectProfile={d => void run(async (signal) => {
              const ds = await refreshDestinations(signal)
              const current = d.inventory && matchingDestination({
                destinationId: d.inventory.destinationId,
                recoveryScopeId: d.inventory.recoveryScopeId,
                ...(d.workerId
                  ? { workerId: d.workerId }
                  : {}),
              }, ds)
              if (!current)
                throw new Error('Reconnect the reviewed destination before inspecting its profile.')
              batch(() => {
                setDraft(undefined)
                setSelection([current.route])
                setOpenTool(SetupTool.COMPLETION)
                setModal(undefined)
              })
            })}
            resultRows={results()}
            unappliedRows={skipped()}
            comparison={comparison()}
            backToBatch={backToBatchHandler()}
            onResultInspect={(entry, change, trigger) => {
              const returnTo = returnFrom('results', trigger)
              void run(async (signal) => {
                const ds = await refreshDestinations(signal)
                const d = ds.find(host => host.route === entry.destination.route)
                if (!d?.inventory || d.error || (entry.destination.inventory && !matchesReviewScope(d, reviewScope(entry.destination))))
                  throw new Error('Reconnect the reviewed destination before continuing.')
                setParentBatch(results().map(r => r.member))
                const resource = d.inventory.resources.find(r => r.id === change?.resourceId)
                if (resource && change?.nextAction === SetupRecovery.REVIEW_EDIT) {
                  openExactRepair(d, resource, returnTo, entry.intent)
                }
                else if (change?.nextAction === SetupRecovery.REVIEW_AGAIN && entry.intent) {
                  await previewIntent({ destination: d, intent: entry.intent }, returnTo, signal)
                }
                else if (change?.nextAction === SetupRecovery.REVIEW_AGAIN) {
                  const tool = optionCaseToTool(change.key?.option.case)
                  const next: EditableReviewDraft = {
                    kind: 'editable',
                    returnTo,
                    selection: [d.route],
                    mode: SetupMode.CONFIGURE,
                    task: initialTask([d.inventory], tool),
                    overrides: {},
                  }
                  await previewEditableDraft(next, [d], signal)
                }
                else {
                  batch(() => {
                    setSelection([d.route])
                    setOpenTool(change?.nextAction === SetupRecovery.RESOLVE_PROFILE
                      ? SetupTool.COMPLETION
                      : undefined)
                    setModal(undefined)
                  })
                }
              })
            }}
            onResultRecover={recover}
            onResultCompare={(row, id) => void run(async (signal) => {
              const ds = await refreshDestinations(signal)
              const d = matchingDestination(row.member, ds)
              if (!d)
                throw new Error('Reconnect the reviewed destination before comparing its backup.')
              const { changes, destinationId } = await setupClient(d.workerId).previewSetup({
                intent: {
                  mode: SetupMode.CONFIGURE,
                  destinationId: row.member.destinationId,
                  compareResourceIds: [id],
                },
              }, { signal })
              const change = changes.find(c => c.resourceId === id)
              if (!change || destinationId !== row.member.destinationId)
                throw new Error('The destination could not identify this backup.')
              signal.throwIfAborted()
              setComparison({
                label: d.label,
                summary: change.summary,
                paths: change.paths,
                diff: change.diff,
                truncated: change.diffTruncated,
              })
            })}
            onResultRetire={row => void run(async (signal) => {
              const ds = await refreshDestinations(signal)
              if (!matchingDestination(row.member, ds))
                throw new Error('Reconnect the reviewed destination before checking admission.')
              setupSession().check()
              signal.throwIfAborted()
              const { receipt: reply } = await setupClient(row.member.workerId).retireSetup(row.member, { signal })
              const receipt = checkedReceipt(row.member, reply)
              await rememberObservedAdmissions([
                { ...row, receipt },
              ])
              await showMembers(results().map(r => r.member), signal, ds)
            })}
            onResultRefresh={() => void run(async signal => showMembers(results().map(r => r.member), signal, await refreshDestinations(signal)))}
            onResultDone={status}
            onOpenHistory={earlier}
          />
        )}
      </Show>

      <Show when={modal()?.kind === 'history'}>
        <SetupHistoryDialog
          busy={busy()}
          error={error()}
          historyError={historyError()}
          invalidHistory={invalidHistory()}
          historyRows={historyRows()}
          unGrouped={unGrouped()}
          onViewMembers={openMembers}
          onForgetBatch={b => void run(async (signal) => {
            const rows = await visitSetupDestinations(b.destinations, m => readMember(m, destinations(), signal))
            if (!rows.every(row => hasFinished(row, true)))
              throw new Error('Resolve unfinished operations before clearing their batch history.')
            await setupSession().forget(b)
            const forgottenOps = new Set(b.destinations.map(m => m.operationId))
            setResults(prev => prev.filter(row => !forgottenOps.has(row.member.operationId)))
            const { batches } = await loadHistory()
            setUngrouped(await discoverHistory(destinations(), batches, signal))
          })}
          onRefresh={earlier}
          onClose={() => {
            batch(() => {
              setModal(undefined)
              setError('')
            })
          }}
        />
      </Show>

      <Show when={dialog()} keyed>
        {state => (
          <RepairDialog
            destination={state.reviewed.destination}
            resource={state.resource}
            intent={state.reviewed.intent}
            decide={decide}
            onClose={closeDialog}
          />
        )}
      </Show>
    </div>
  )
}
