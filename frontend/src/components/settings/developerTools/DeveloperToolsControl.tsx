import type { MessageInitShape } from '@bufbuild/protobuf'
import type { DestinationHistory, MemberResult } from './setupHistory'
import type { ReviewedDestination } from './SetupReview'
import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { InspectSetupResponse, SetupIntent, SetupPredecessor, SetupReceipt, SetupRepair, SetupResource, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { create } from '@bufbuild/protobuf'
import { batch, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch } from 'solid-js'
import { checkedReceipt, inspectDestinations, reviewedRequest, setupClient, setupPickerRoutes, visitSetupDestinations } from '~/api/developerTools'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { useAuth } from '~/context/AuthContext'
import { SetupAction, SetupEditDecision, SetupIntentSchema, SetupMode, SetupPredecessorSchema, SetupRecovery, SetupRepairSchema, SetupRunState, SetupSuggestion, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { ChannelError } from '~/lib/channelError'
import { setupSession } from '~/lib/developerToolsReceipts'
import { formatErrorMessage } from '~/lib/errors'
import { randomUUID } from '~/lib/idGenerator'
import { DestinationPicker } from './DestinationPicker'
import * as styles from './DeveloperTools.css'
import { RepairDialog } from './RepairDialog'
import { SetupChoices } from './SetupChoices'
import { admissionConfirmed, discoverHistory, hasFinished, matchingDestination, memberFor, readMember, readOperation, settledVerification, verificationReceipt } from './setupHistory'
import { SetupResults } from './SetupResults'
import { SetupReview } from './SetupReview'
import { SetupStatus } from './SetupStatus'
import { initialTask, projectChoices, selectedResourceRevisions } from './sharedChoices'

type ReturnView = 'status' | 'results'
type View = ReturnView | 'choices' | 'review' | 'history'
interface ReviewReturn {
  view: ReturnView
  selection: string[]
  trigger: HTMLButtonElement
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
type ReviewDraft = EditableReviewDraft | ExactReviewDraft
interface RepairReview {
  draft: ReviewDraft
  reviewed: ReviewedIntent
  resource: SetupResource
  trigger: HTMLButtonElement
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

function retainDecisions(decisions: ScopedDecisions, host: InspectSetupResponse, overrides: Overrides, singleDestination: boolean): ScopedDecisions {
  if (!decisions.repairs.length)
    return decisions
  const files = selectedResourceRevisions(host, overrides)
  const approved = decisions.protectedFiles
  const stillApproved = singleDestination && approved?.size === files.size && [...files].every(([id, revision]) => approved?.get(id) === revision)
  return {
    ...decisions,
    repairs: decisions.repairs.filter(repair => files.get(repair.resourceId) === repair.revision
      && (repair.decision === SetupEditDecision.KEEP || stillApproved)),
    protectedFiles: stillApproved ? approved : undefined,
  }
}

export function DeveloperToolsControl() {
  const auth = useAuth()
  return <Show keyed when={auth.workerTrustScope()}>{scope => scope.userId && !scope.signal.aborted && <DeveloperToolsSession />}</Show>
}

function DeveloperToolsSession() {
  const [view, setView] = createSignal<View>('status')
  const [destinations, setDestinations] = createSignal<SetupDestination[]>([])
  const [selection, setSelection] = createSignal<string[]>([])
  const [draft, setDraft] = createSignal<ReviewDraft>()
  const [openTool, setOpenTool] = createSignal<SetupTool>()
  const [review, setReview] = createSignal<ReviewedDestination[]>([])
  const [results, setResults] = createSignal<MemberResult[]>([])
  const [history, setHistory] = createSignal<SetupBatch[]>([])
  const [unGrouped, setUngrouped] = createSignal<DestinationHistory[]>([])
  const historyRows = createMemo(() => {
    const byRoute = new Map(unGrouped().map(h => [h.destination.route, h]))
    return history().map((batch) => {
      const destinations = batch.destinations.map((member) => {
        const d = byRoute.get(member.workerId ?? 'desktop')
        const sameHost = d?.destination.inventory?.destinationId === member.destinationId
        return {
          label: (sameHost ? d?.destination.label : undefined) ?? member.workerId ?? 'This computer',
          summary: sameHost
            ? d?.summaries.get(member.operationId)
            : undefined,
        }
      })
      const created = destinations.reduce((last, d) => {
        const timestamp = new Date(Number(d.summary?.createdUnixMillis ?? 0)).getTime()
        return Number.isFinite(timestamp)
          ? Math.max(last, timestamp)
          : last
      }, 0)
      return { batch, destinations, created }
    }).sort((a, b) => b.created - a.created)
  })
  const [invalidHistory, setInvalidHistory] = createSignal<string[]>([])
  const [listingError, setListingError] = createSignal<string>()
  const [discovering, setDiscovering] = createSignal(false)
  const [historyError, setHistoryError] = createSignal('')
  const [error, setError] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [dialog, setDialog] = createSignal<RepairReview>()
  const [comparison, setComparison] = createSignal<string>()
  const [parentBatch, setParentBatch] = createSignal<SetupMember[]>([])
  const selectedRoutes = () => {
    const current = draft()
    return current?.kind === 'editable'
      ? current.selection
      : selection()
  }
  const active = createMemo(() => destinations().filter(d => selectedRoutes().includes(d.route)))
  const inventories = createMemo(() => active().flatMap(d => d.inventory && !d.error
    ? [d.inventory]
    : []))
  let controller = new AbortController()
  let discovery = new AbortController()
  let root!: HTMLDivElement
  let initialized = false
  const [skipped, setSkipped] = createSignal<ReviewedDestination[]>([])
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
  async function refreshDestinations(signal: AbortSignal, progressive = false) {
    discovery.abort()
    discovery = new AbortController()
    const own = discovery
    signal = AbortSignal.any([signal, own.signal])
    const publish = ({ destinations: ds, listingError }: Awaited<ReturnType<typeof inspectDestinations>>, complete = false) => {
      signal.throwIfAborted()
      setDestinations(ds)
      setListingError(listingError)
      if (!initialized && !selection().length) {
        const initial = ds.find(d => !d.workerId && d.inventory) ?? (complete && ds.length === 1
          ? ds[0]
          : undefined)
        if (initial)
          setSelection([initial.route])
        initialized = !!initial || complete
      }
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
      setView('status')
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
  function returnFrom(view: ReturnView, trigger: HTMLButtonElement): ReviewReturn {
    return {
      view,
      selection: selection(),
      trigger,
    }
  }
  function edit(returnTo: ReviewReturn, tool?: SetupTool, mode = SetupMode.CONFIGURE, destination?: SetupDestination, predecessors: SetupPredecessor[] = []) {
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
          : inventories(), tool),
        overrides: {},
        ...destination && predecessors.length
          ? {
              decisions: {
                scope: reviewScope(destination),
                repairs: [],
                predecessors,
              },
            }
          : {},
      })
      setView('choices')
    })
  }
  function editableDraft() {
    const current = draft()
    if (current?.kind !== 'editable')
      throw new Error('Developer tools choices require an editable draft.')
    return current
  }
  function finishDraft() {
    const current = draft()
    setSelection(current?.kind === 'exact' && current.returnTo.view === 'results'
      ? [current.reviewed.destination.route]
      : selectedRoutes())
    setDraft(undefined)
  }
  function restoreFocus(previous: HTMLButtonElement) {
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
  function cancel() {
    const returnTo = draft()!.returnTo
    batch(() => {
      setSelection(returnTo.selection)
      setDraft(undefined)
      setView(returnTo.view)
      setError('')
    })
    queueMicrotask(() => restoreFocus(returnTo.trigger))
  }
  function editSelection() {
    if (draft()?.kind !== 'editable') {
      cancel()
      return
    }
    setView('choices')
    queueMicrotask(() => root.querySelector<HTMLElement>('[data-setup-entry="review-changes"]')?.focus())
  }
  function changeSelection(ids: string[]) {
    initialized = true
    batch(() => {
      if (view() === 'choices') {
        const current = editableDraft()
        let decisions = current.decisions
        if (decisions && !ids.includes(decisions.scope.route))
          decisions = undefined
        if (decisions && ids.length !== 1)
          decisions = keepOnly(decisions)
        setDraft({ ...current, selection: ids, decisions })
      }
      else {
        setSelection(ids)
      }
      setError('')
    })
  }
  function changeOverrides(overrides: Overrides) {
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
    const batches = write
      ? await session.history()
      : (await loadHistory()).batches
    const available = destinations()
    const pending = new Set<string>()
    await visitSetupDestinations(ds, async (d) => {
      for (const batch of batches) {
        for (const member of batch.destinations) {
          if (d.inventory?.destinationId !== member.destinationId)
            continue
          const unconfirmed = [
            member.operationId,
            ...member.verificationOperationIds ?? [],
          ]
            .filter(id => !member.confirmedOperationIds?.includes(id))
          for (const operationId of unconfirmed) {
            if (!await admissionConfirmed(member, operationId, available, signal)) {
              // An inaccessible namespace must keep its old UUID. It can
              // only hold up dispatch on the same route and recovery scope.
              if (d.workerId === member.workerId && (!member.recoveryScopeId || d.inventory.recoveryScopeId === member.recoveryScopeId))
                pending.add(d.route)
              continue
            }
            await session.confirmAdmission(batch.batchId, member, operationId)
          }
        }
      }
    })
    signal.throwIfAborted()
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
          throw new Error('A previous operation is awaiting confirmation. Open Earlier results to check admission before reviewing another change.')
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
          ...intent
            ? { intent }
            : {},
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
      setView('review')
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
  function reviewSetting(d: SetupDestination, setting: ReviewedSetting, trigger: HTMLButtonElement) {
    const returnTo = returnFrom('status', trigger)
    void run(signal => previewSetting(d, setting, returnTo, signal))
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
      setDestinations(all => all.map(d => d === destination
        ? refreshed
        : d))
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
  function previewChoices(current: EditableReviewDraft, hosts: SetupDestination[], signal: AbortSignal) {
    const values = {
      ...current.task,
      ...current.overrides,
    }
    const original = current.decisions
    const destination = original && hosts.find(d => matchesReviewScope(d, original.scope))
    const decisions = original && (destination?.inventory && !destination.error
      ? retainDecisions(original, destination.inventory, values, current.selection.length === 1)
      : keepOnly(original))
    const next = { ...current, decisions }
    return previewDraft(next, hosts, (d) => {
      const scoped = decisions?.scope.route === d.route
        ? decisions
        : undefined
      if (scoped && !matchesReviewScope(d, scoped.scope))
        throw new Error('Reconnect the reviewed destination before continuing.')
      return projectChoices(d.inventory!, values, current.mode, scoped?.repairs, scoped?.predecessors)
    }, signal)
  }
  function preview() {
    const current = editableDraft()
    const hosts = active()
    const scope = current.selection.length === 1 && current.decisions?.protectedFiles
      ? current.decisions.scope
      : undefined
    const destination = scope && hosts.find(d => matchesReviewScope(d, scope) && !d.error)
    if (!scope || !destination) {
      void run(signal => previewChoices(current, hosts, signal))
      return
    }
    void run(async (signal) => {
      const refreshed = await refreshProtectedDestination(destination, scope, signal)
      return previewChoices(current, [refreshed], signal)
    })
  }
  async function rememberObservedAdmissions(rows: MemberResult[]) {
    const session = setupSession()
    for (const batch of history()) {
      for (const member of batch.destinations) {
        for (const row of rows) {
          if (row.member.destinationId !== member.destinationId || row.member.workerId !== member.workerId
            || row.member.recoveryScopeId !== member.recoveryScopeId || !row.receipt) {
            continue
          }
          const id = row.member.operationId
          if (member.confirmedOperationIds?.includes(id))
            continue
          const parentId = row.parentReceipt?.operationId === member.operationId
            ? row.parentReceipt.verificationParentOperationId ?? member.operationId
            : member.operationId
          const linked = member.verificationOperationIds?.includes(id)
            && (row.receipt.state === SetupRunState.RETIRED || row.receipt.verificationParentOperationId === parentId)
          if (id === member.operationId || linked)
            await session.confirmAdmission(batch.batchId, member, id)
        }
      }
    }
  }
  async function showMembers(members: SetupMember[], signal: AbortSignal, ds = destinations()) {
    const rows = await visitSetupDestinations(members, m => readMember(m, ds, signal))
    signal.throwIfAborted()
    await rememberObservedAdmissions(rows.flatMap(row => [
      row,
      ...row.verifications ?? [],
    ]))
    signal.throwIfAborted()
    setResults(rows)
    setView('results')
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
  function apply() {
    const approved = review().filter(r => r.preview?.changes.some(c => c.actionable))
    if (busy() || !approved.length)
      return
    void run(async (signal) => {
      const session = setupSession()
      const { batches, pending } = await checkAdmissions(approved.map(r => r.destination), signal, true)
      const rows = approved.filter(r => !pending.has(r.destination.route))
      const excluded = review().filter(r => !rows.includes(r)).map(r => pending.has(r.destination.route)
        ? { ...r, error: 'Resolve the previous operation before starting another.' }
        : r)
      if (!rows.length)
        throw new Error('Resolve the previous operations in Earlier results before applying this review.')
      const members = rows.map(r => memberFor(r.destination, randomUUID(), r.preview!.recoveryScopeId))
      const requests = rows.map((r, i) => reviewedRequest(r.intent!, r.preview!, members[i]!.operationId))
      const savedBatch = await session.remember(members, batches)
      signal.throwIfAborted()
      setHistory(all => [...all, savedBatch])
      setSkipped(excluded)
      const replies = await visitSetupDestinations(rows.map((r, i) => ({ r, i })), async ({ r, i }): Promise<MemberResult> => {
        const member = members[i]!
        try {
          session.check()
          signal.throwIfAborted()
          const { receipt, observed } = await runSetupMutation(member, signal, () => setupClient(member.workerId).applySetup(requests[i]!, { signal }))
          if (!receipt)
            return observed
          await session.confirmAdmission(savedBatch.batchId, member, member.operationId)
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
      batch(() => {
        finishDraft()
        setResults(replies)
        setView('results')
      })
    })
  }
  function openMembers(members: SetupMember[]) {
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
      setView('history')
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
      const next = {
        ...current.draft,
        reviewed: { destination, intent: nextIntent },
      }
      void run(signal => previewExactDraft(next, signal))
      return
    }
    const next: EditableReviewDraft = {
      ...current.draft,
      decisions: {
        scope: reviewScope(destination),
        repairs: nextIntent.repairs,
        predecessors: nextIntent.predecessors,
        protectedFiles: nextIntent.repairs.some(repair => repair.decision === SetupEditDecision.BACK_UP_AND_REPLACE)
          ? selectedResourceRevisions(destination.inventory!, {
              ...current.draft.task,
              ...current.draft.overrides,
            })
          : undefined,
      },
    }
    void run(signal => previewDraft(next, [destination], () => nextIntent, signal))
  }
  async function verify(d: SetupDestination, id: string, revision: string, source: MemberResult | undefined, signal: AbortSignal) {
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
      await session.confirmAdmission(saved.batchId, parent ?? member, member.operationId)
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
        setSelection([d.route])
        setOpenTool(item.key?.option.case === 'cliDirectory'
          ? SetupTool.COMMANDS
          : verificationReceipt(parent) || item.action === SetupAction.VERIFY_SHELL
            ? SetupTool.COMPLETION
            : undefined)
        setView('status')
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
          setResults(rows => rows.map(row => row.member === result.member
            ? {
                ...row,
                ...observed,
              }
            : row))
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
        const uninstall = parent.requestedMode === SetupMode.UNINSTALL_SKILLS || parent.requestedMode === SetupMode.UNINSTALL_COMPLETION
        if (item.nextAction === SetupRecovery.REVIEW_MARKER
          || (uninstall && item.canSupersede && item.nextAction === SetupRecovery.REVIEW_AGAIN)) {
          if (!item.canSupersede)
            throw new Error('Refresh results to find the current operation holding this change.')
          await previewSetting(d, {
            predecessors: [pred],
          }, returnTo, signal, item.nextAction === SetupRecovery.REVIEW_MARKER
            ? item.recoveryMode || SetupMode.CONFIGURE
            : parent.requestedMode)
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
        const key = item.key?.option.case
        const tool = uninstall
          ? parent.requestedMode === SetupMode.UNINSTALL_SKILLS
            ? SetupTool.SKILLS
            : SetupTool.COMPLETION
          : key === 'cliDirectory'
            ? SetupTool.COMMANDS
            : key === 'skillName' || key === 'skillTarget' || key === 'startupUpdates'
              ? SetupTool.SKILLS
              : SetupTool.COMPLETION
        const mode = uninstall ? parent.requestedMode : SetupMode.CONFIGURE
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
          setSelection([d.route])
          setOpenTool(item.nextAction === SetupRecovery.RESOLVE_PROFILE
            ? SetupTool.COMPLETION
            : undefined)
          setView('status')
        }
        else {
          edit(returnTo, tool, mode, d, predecessors)
        }
      }
    })
  }
  return (
    <div ref={root} class={styles.panel} data-testid="developer-tools">
      <Show when={historyError()}><p role="alert">{historyError()}</p></Show>
      <Show when={error() && !historyError()}><p role="alert">{error()}</p></Show>
      <Show when={busy() || discovering()}><p role="status">Contacting destinations…</p></Show>
      <Show when={listingError()}>
        {message => (
          <p role="status">
            Worker list unavailable.
            {message()}
          </p>
        )}
      </Show>
      <Show when={invalidHistory().length && view() !== 'history'}><p role="status">Setup history contains invalid batches. Open Earlier results to see the saved IDs.</p></Show>
      <Show when={view() === 'status' || view() === 'choices'}>
        <DestinationPicker disabled={busy()} choices={setupPickerRoutes(destinations(), selectedRoutes())} selected={selectedRoutes()} onChange={changeSelection} />
      </Show>
      <Switch>
        <Match when={view() === 'status'}>
          <SetupStatus
            selected={active()}
            discovering={discovering()}
            openTool={openTool()}
            refresh={status}
            history={earlier}
            backToBatch={parentBatch().length
              ? () => void run(signal => showMembers(parentBatch(), signal))
              : undefined}
            busy={busy()}
            edit={(trigger, tool, mode) => edit(returnFrom('status', trigger), tool, mode)}
            repair={(d, r, trigger) => openExactRepair(d, r, returnFrom('status', trigger))}
            verify={(d, r) => void run(signal => verify(d, r.id, r.revision, undefined, signal))}
            suggestions={(d, value, trigger) => reviewSetting(d, { setSuggestions: value }, trigger)}
            startupUpdates={(d, selected, trigger) => reviewSetting(d, {
              changes: [
                {
                  key: {
                    option: { case: 'startupUpdates', value: {} },
                  },
                  selected,
                },
              ],
            }, trigger)}
          />
        </Match>
        <Match when={view() === 'choices'}>
          <h3>
            {editableDraft().mode === SetupMode.CONFIGURE
              ? 'Choose tools'
              : 'Choose installed items to uninstall'}
          </h3>
          <fieldset class={styles.controls} disabled={busy()}>
            <SetupChoices
              task={editableDraft().task}
              mode={editableDraft().mode}
              hosts={inventories()}
              overrides={editableDraft().overrides}
              onChange={changeOverrides}
            />
          </fieldset>
          <div class={actionsFooter}>
            <button type="button" class="outline" onClick={cancel} disabled={busy()}>Cancel</button>
            <button type="button" data-setup-entry="review-changes" disabled={busy() || !inventories().length} onClick={preview}>Review changes</button>
          </div>
        </Match>
        <Match when={view() === 'review'}>
          <SetupReview
            rows={review()}
            disabled={busy()}
            allowApply={!invalidHistory().length && !historyError()}
            onRepair={selectedRoutes().length === 1 || draft()?.kind === 'exact'
              ? repairReview
              : undefined}
            onInspectProfile={d => void run(async (signal) => {
              const ds = await refreshDestinations(signal)
              const current = d.inventory && matchingDestination({
                destinationId: d.inventory.destinationId,
                recoveryScopeId: d.inventory.recoveryScopeId,
                ...d.workerId
                  ? { workerId: d.workerId }
                  : {},
              }, ds)
              if (!current)
                throw new Error('Reconnect the reviewed destination before inspecting its profile.')
              batch(() => {
                setDraft(undefined)
                setSelection([current.route])
                setOpenTool(SetupTool.COMPLETION)
                setView('status')
              })
            })}
            onEdit={editSelection}
            onApply={apply}
            onHistory={earlier}
          />
        </Match>
        <Match when={view() === 'results'}>
          <SetupResults
            rows={results()}
            unapplied={skipped()}
            comparison={comparison()}
            inspect={(entry, change, trigger) => {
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
                  edit(returnTo, change.key?.option.case === 'cliDirectory'
                    ? SetupTool.COMMANDS
                    : change.key?.option.case === 'skillName' || change.key?.option.case === 'skillTarget'
                      ? SetupTool.SKILLS
                      : SetupTool.COMPLETION, SetupMode.CONFIGURE, d)
                }
                else {
                  setSelection([d.route])
                  setOpenTool(change?.nextAction === SetupRecovery.RESOLVE_PROFILE
                    ? SetupTool.COMPLETION
                    : undefined)
                  setView('status')
                }
              })
            }}
            disabled={busy()}
            recover={recover}
            compare={(row, id) => void run(async (signal) => {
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
              setComparison([
                d.label,
                change.summary,
                ...change.paths,
                change.diff,
                change.diffTruncated ? 'Comparison truncated.' : '',
              ].filter(Boolean).join('\n'))
            })}
            retire={row => void run(async (signal) => {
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
            refresh={() => void run(async signal => showMembers(results().map(r => r.member), signal, await refreshDestinations(signal)))}
            history={earlier}
            status={status}
            backToBatch={parentBatch().length && !parentBatch().every(m => results().some(r => r.member.operationId === m.operationId))
              ? () => openMembers(parentBatch())
              : undefined}
          />

        </Match>
        <Match when={view() === 'history'}>
          <h3>Earlier results</h3>
          <For each={invalidHistory()}>
            {id => (
              <p role="alert">
                Batch
                {id}
                {' '}
                contains invalid setup history. Use the individual destination receipts to check its operations.
              </p>
            )}
          </For>
          <Show when={!historyError()}>
            <For each={historyRows()}>
              {({ batch: b, created, destinations: machines }) => (
                <div class={styles.card}>
                  <strong>
                    Batch
                    {' '}
                    {b.batchId}
                  </strong>
                  <Show when={created > 0}><time dateTime={new Date(created).toISOString()}>{new Date(created).toLocaleString()}</time></Show>
                  <ul>
                    <For each={machines}>
                      {machine => (
                        <li>
                          {machine.label}
                          {' '}
                          ·
                          {' '}
                          {machine.summary
                            ? `${machine.summary.outstandingItems} remaining steps`
                            : 'Awaiting destination status'}
                        </li>
                      )}
                    </For>
                  </ul>
                  <div class={actionsFooter}>
                    <ConfirmButton
                      class="ghost"
                      disabled={busy()}
                      confirmLabel="Remove grouping from this browser?"
                      onClick={() => void run(async (signal) => {
                        const rows = await visitSetupDestinations(b.destinations, m => readMember(m, destinations(), signal))
                        if (!rows.every(row => hasFinished(row, true)))
                          throw new Error('Resolve unfinished operations before clearing their batch history.')
                        await setupSession().forget(b)
                        const { batches } = await loadHistory()
                        setUngrouped(await discoverHistory(destinations(), batches, signal))
                      })}
                    >
                      Remove local grouping
                    </ConfirmButton>
                    <button type="button" class="outline" onClick={() => openMembers(b.destinations)}>
                      View results for
                      {' '}
                      {b.destinations.length}
                      {' '}
                      destinations
                    </button>
                  </div>
                </div>
              )}
            </For>
            <h4>Individual destination receipts</h4>
            <p class={styles.metadata}>These operations have no saved grouping in this browser. An offline destination may hold more results.</p>
            <For each={unGrouped()}>
              {h => (
                <section class={styles.card}>
                  <strong>{h.destination.label}</strong>
                  <Show when={h.error}><p>{h.error}</p></Show>
                  <For each={h.members}>{m => <button type="button" class="outline" onClick={() => openMembers([m])}>{m.operationId}</button>}</For>
                </section>
              )}
            </For>
          </Show>
          <div class={actionsFooter}>
            <button type="button" class="outline" disabled={busy()} onClick={earlier}>Refresh history</button>
            <button type="button" onClick={status}>Current status</button>
          </div>
        </Match>
      </Switch>
      <Show when={dialog()}>{state => <RepairDialog destination={state().reviewed.destination} resource={state().resource} intent={state().reviewed.intent} decide={decide} onClose={closeDialog} />}</Show>
    </div>
  )
}
