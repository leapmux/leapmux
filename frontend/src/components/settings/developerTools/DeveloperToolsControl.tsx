import type { MessageInitShape } from '@bufbuild/protobuf'
import type { DestinationHistory, MemberResult } from './setupHistory'
import type { ReviewedDestination } from './SetupReview'
import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { SetupEditDecision, SetupIntent, SetupPredecessor, SetupRepair, SetupResource, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { create } from '@bufbuild/protobuf'
import { createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch } from 'solid-js'
import { checkedReceipt, inspectDestinations, reviewedRequest, setupClient, visitSetupDestinations } from '~/api/developerTools'
import { isTauriApp } from '~/api/platformBridge'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { useAuth } from '~/context/AuthContext'
import { SetupAction, SetupIntentSchema, SetupMode, SetupPredecessorSchema, SetupRecovery, SetupRepairSchema, SetupSuggestion, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupSession } from '~/lib/developerToolsReceipts'
import { formatErrorMessage } from '~/lib/errors'
import { randomUUID } from '~/lib/idGenerator'
import { DestinationPicker } from './DestinationPicker'
import * as styles from './DeveloperTools.css'
import { RepairDialog } from './RepairDialog'
import { SetupChoices } from './SetupChoices'
import { discoverHistory, hasFinished, matchingDestination, memberFor, readMember, verificationReceipt } from './setupHistory'
import { SetupResults } from './SetupResults'
import { SetupReview } from './SetupReview'
import { SetupStatus } from './SetupStatus'
import { includesResource, initialTask, projectChoices } from './sharedChoices'

type View = 'status' | 'choices' | 'review' | 'results' | 'history'
export function DeveloperToolsControl() {
  const auth = useAuth()
  return <Show keyed when={auth.workerTrustScope()}>{scope => scope.userId && !scope.signal.aborted && <DeveloperToolsSession />}</Show>
}

function DeveloperToolsSession() {
  const [view, setView] = createSignal<View>('status')
  const [destinations, setDestinations] = createSignal<SetupDestination[]>([])
  const [selection, setSelection] = createSignal<string[]>([])
  const [task, setTask] = createSignal<Overrides>({})
  const [overrides, setOverrides] = createSignal<Overrides>({})
  const [openTool, setOpenTool] = createSignal<SetupTool>()
  const [mode, setMode] = createSignal(SetupMode.CONFIGURE)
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
  const [historyError, setHistoryError] = createSignal('')
  const [error, setError] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [dialog, setDialog] = createSignal<{ d: SetupDestination, r: SetupResource, trigger: HTMLElement | null }>()
  const [comparison, setComparison] = createSignal<string>()
  const [parentBatch, setParentBatch] = createSignal<SetupMember[]>([])
  const active = createMemo(() => destinations().filter(d => selection().includes(d.route)))
  const inventories = createMemo(() => active().flatMap(d => d.inventory && !d.error
    ? [d.inventory]
    : []))
  let priorSelection: string[] = []
  let priorView: View = 'status'
  let enteredFromRepair = false
  let repairs: SetupRepair[] = []
  let predecessors: SetupPredecessor[] = []
  let controller = new AbortController()
  let root!: HTMLDivElement
  let reviewTrigger: HTMLElement | null = null
  let initialized = false
  const [skipped, setSkipped] = createSignal<ReviewedDestination[]>([])
  onCleanup(() => controller.abort())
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
      const batches = await setupSession().history()
      setHistory(batches)
      setHistoryError('')
      return batches
    }
    catch (err) {
      setHistoryError(`Setup history is unavailable. ${formatErrorMessage(err)}`)
      throw err
    }
  }
  async function refreshDestinations(signal: AbortSignal) {
    const ds = await inspectDestinations(signal)
    signal.throwIfAborted()
    setDestinations(ds)
    if (!initialized) {
      const initial = ds.find(d => !d.workerId) ?? (ds.length === 1
        ? ds[0]
        : undefined)
      setSelection(initial
        ? [initial.route]
        : [])
      initialized = true
    }
    return ds
  }
  function status() {
    setOpenTool(undefined)
    setParentBatch([])
    setView('status')
    setComparison(undefined)
    void run(async (signal) => {
      await Promise.all([
        refreshDestinations(signal),
        loadHistory(),
      ])
    })
  }
  onMount(status)
  function edit(tool?: SetupTool, nextMode = SetupMode.CONFIGURE) {
    priorSelection = [
      ...selection(),
    ]
    priorView = view()
    reviewTrigger = document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null
    repairs = []
    predecessors = []
    enteredFromRepair = false
    setError('')
    if (view() === 'status')
      setParentBatch([])
    setMode(nextMode)
    setTask(initialTask(inventories(), tool))
    setOverrides({})
    setView('choices')
  }
  function cancel() {
    setSelection(priorSelection)
    setView(priorView)
    setError('')
    queueMicrotask(() => {
      const key = reviewTrigger?.dataset.setupEntry
      const trigger = key
        ? Array.from(root.querySelectorAll<HTMLElement>('[data-setup-entry]')).find(el => el.dataset.setupEntry === key)
        : reviewTrigger
      const details = trigger?.closest('details')
      if (details)
        details.open = true
      trigger?.focus()
    })
  }
  function changeSelection(ids: string[]) {
    repairs = []
    predecessors = []
    setSelection(ids)
    setError('')
  }
  async function checkAdmissions(ds: SetupDestination[], signal: AbortSignal) {
    const batches = await loadHistory()
    const relevant = batches.flatMap(b => b.destinations.filter(m => matchingDestination(m, ds)))
    const old = await visitSetupDestinations(relevant, m => readMember(m, ds, signal))
    signal.throwIfAborted()
    const pending = new Set(old.filter(r => !r.receipt || r.verifications?.some(v => !v.receipt)).map(r => matchingDestination(r.member, ds)!.route))
    return { batches, pending }
  }
  async function previewRows(ds: SetupDestination[], intentFor: (host: SetupDestination) => SetupIntent, signal: AbortSignal) {
    const { pending } = await checkAdmissions(ds, signal)
    const rows = await visitSetupDestinations(ds, async (d): Promise<ReviewedDestination> => {
      try {
        if (pending.has(d.route))
          throw new Error('A previous operation is awaiting confirmation. Open Earlier results to check admission before reviewing another change.')
        if (!d.inventory || d.error)
          throw new Error(d.error ?? 'Offline · excluded from Apply.')
        if (ds.some(other => other.route !== d.route && other.inventory?.destinationId === d.inventory!.destinationId))
          throw new Error('These routes reach the same installation and account. Select one route.')
        const intent = intentFor(d)
        const preview = await setupClient(d.workerId).previewSetup({ intent }, { signal })
        if (preview.destinationId !== intent.destinationId)
          throw new Error('The preview belongs to another destination.')
        return { destination: d, intent, preview }
      }
      catch (err) {
        signal.throwIfAborted()
        return {
          destination: d,
          error: formatErrorMessage(err),
        }
      }
    })
    signal.throwIfAborted()
    setReview(rows)
    setView('review')
  }
  type ReviewedSetting = Partial<Pick<MessageInitShape<typeof SetupIntentSchema>, 'setSuggestions' | 'changes' | 'predecessors'>>
  async function previewSetting(d: SetupDestination, setting: ReviewedSetting, signal: AbortSignal, mode = SetupMode.CONFIGURE) {
    priorView = view()
    priorSelection = selection()
    enteredFromRepair = true
    reviewTrigger = document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null
    const intent = create(SetupIntentSchema, { destinationId: d.inventory!.destinationId, mode, ...setting })
    await previewRows([d], () => intent, signal)
  }
  function reviewSetting(d: SetupDestination, setting: ReviewedSetting) {
    void run(signal => previewSetting(d, setting, signal))
  }
  function preview() {
    void run(signal => previewRows(active(), d => projectChoices(d.inventory!, {
      ...task(),
      ...overrides(),
    }, mode(), repairs, predecessors), signal))
  }
  async function showMembers(members: SetupMember[], signal: AbortSignal, ds = destinations()) {
    const rows = await visitSetupDestinations(members, m => readMember(m, ds, signal))
    signal.throwIfAborted()
    setResults(rows)
    setView('results')
  }
  function apply() {
    const approved = review().filter(r => r.preview?.changes.some(c => c.actionable))
    if (busy() || !approved.length)
      return
    void run(async (signal) => {
      const session = setupSession()
      const { batches, pending } = await checkAdmissions(approved.map(r => r.destination), signal)
      const rows = approved.filter(r => !pending.has(r.destination.route))
      const excluded = review().filter(r => !rows.includes(r)).map(r => pending.has(r.destination.route)
        ? { ...r, error: 'Resolve the previous operation before starting another.' }
        : r)
      if (!rows.length)
        throw new Error('Resolve the previous operations in Earlier results before applying this review.')
      const members = rows.map(r => memberFor(r.destination, randomUUID()))
      const requests = rows.map((r, i) => reviewedRequest(r.intent!, r.preview!, members[i]!.operationId))
      const batch = await session.remember(members, batches)
      signal.throwIfAborted()
      setHistory(all => [...all, batch])
      setSkipped(excluded)
      const replies = await visitSetupDestinations(rows.map((r, i) => ({ r, i })), async ({ r, i }): Promise<MemberResult> => {
        const member = members[i]!
        try {
          session.check()
          signal.throwIfAborted()
          const response = await setupClient(member.workerId).applySetup(requests[i]!, { signal })
          return {
            member,
            label: r.destination.label,
            receipt: checkedReceipt(member, response.receipt),
          }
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
      setResults(replies)
      setView('results')
    })
  }
  function openMembers(members: SetupMember[]) {
    setParentBatch([])
    setSkipped([])
    setComparison(undefined)
    void run(signal => showMembers(members, signal))
  }
  function earlier() {
    setView('history')
    setComparison(undefined)
    void run(async (signal) => {
      const ds = await refreshDestinations(signal)
      const batches = await loadHistory()
      const items = await discoverHistory(ds, batches, signal)
      signal.throwIfAborted()
      setUngrouped(items)
    })
  }
  function repair(d: SetupDestination, r: SetupResource) {
    setDialog({
      d,
      r,
      trigger: document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null,
    })
  }
  function closeDialog() {
    const trigger = dialog()?.trigger
    setDialog(undefined)
    queueMicrotask(() => trigger?.focus())
  }
  function decide(decision: SetupEditDecision) {
    const current = dialog()!
    closeDialog()
    if (view() !== 'review') {
      priorView = view()
      priorSelection = selection()
      enteredFromRepair = true
      setSelection([current.d.route])
      setMode(SetupMode.CONFIGURE)
      setOverrides({})
      setTask(Object.fromEntries([SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS].map(tool => [`tool:${tool}`, false])))
    }
    repairs = [
      ...repairs.filter(r => r.resourceId !== current.r.id),
      create(SetupRepairSchema, {
        decision,
        resourceId: current.r.id,
        revision: current.r.revision,
      }),
    ]
    preview()
  }
  async function verify(d: SetupDestination, id: string, revision: string, source: MemberResult | undefined, signal: AbortSignal) {
    const session = setupSession()
    const { batches, pending } = await checkAdmissions([d], signal)
    if (pending.has(d.route))
      throw new Error('Resolve the previous operation before starting verification.')
    const member = memberFor(d, randomUUID())
    const sourceReceipt = source?.receipt
    const original = sourceReceipt?.verificationParentOperationId ?? source?.member.operationId ?? ''
    const parent = source
      ? memberFor(d, original || source.member.operationId)
      : undefined
    const group = parent && batches.find(b => b.destinations.some(m => m.operationId === parent.operationId && m.workerId === parent.workerId && m.destinationId === parent.destinationId))
    const saved = group && parent
      ? await session.linkVerification(group.batchId, parent, member.operationId, batches)
      : await session.remember(parent
          ? [
              {
                ...parent,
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
      }, { signal })
      if (checkedReceipt(member, reply.receipt).verificationParentOperationId !== original)
        throw new Error('The destination returned a verification for another operation.')
    }
    finally {
      signal.throwIfAborted()
      await showMembers(saved.destinations, signal)
    }
  }
  function recover(result: MemberResult, item?: SetupResultItem) {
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
        const reply = await rpc.resumeSetup(result.member, { signal })
        checkedReceipt(result.member, reply.receipt)
        await showMembers(results().map(r => r.member), signal, ds)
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
          }, signal, item.nextAction === SetupRecovery.REVIEW_MARKER
            ? SetupMode.CONFIGURE
            : parent.requestedMode)
          return
        }
        if (item.setSuggestions !== SetupSuggestion.UNSPECIFIED) {
          await previewSetting(d, {
            setSuggestions: item.setSuggestions,
            predecessors: item.canSupersede
              ? [pred]
              : [],
          }, signal)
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
        edit(tool, uninstall ? parent.requestedMode : SetupMode.CONFIGURE)
        setSelection([d.route])
        predecessors = item.canSupersede
          ? [pred]
          : []
        if (item.nextAction === SetupRecovery.REVIEW_EDIT && resource) {
          setView('results')
          repair(d, resource)
        }
        else if (item.nextAction === SetupRecovery.RECONNECT || item.nextAction === SetupRecovery.RESOLVE_PROFILE) {
          setOpenTool(item.nextAction === SetupRecovery.RESOLVE_PROFILE
            ? SetupTool.COMPLETION
            : undefined)
          setView('status')
        }
      }
    })
  }
  return (
    <div ref={root} class={styles.panel} data-testid="developer-tools">
      <Show when={historyError()}><p role="alert">{historyError()}</p></Show>
      <Show when={error() && !historyError()}><p role="alert">{error()}</p></Show>
      <Show when={busy()}><p role="status">Contacting destinations…</p></Show>
      <Show when={view() === 'status' || view() === 'choices'}>
        <fieldset disabled={busy()} class={styles.controls}><DestinationPicker choices={destinations()} selected={selection()} onChange={changeSelection} /></fieldset>
      </Show>
      <Show when={view() === 'status' && parentBatch().length}>
        <button type="button" class="outline" onClick={() => void run(signal => showMembers(parentBatch(), signal))}>All destination results</button>
      </Show>
      <Switch>
        <Match when={view() === 'status'}>
          <SetupStatus
            selected={active()}
            openTool={openTool()}
            busy={busy()}
            edit={edit}
            repair={(d, r) => {
              repairs = []
              predecessors = []
              repair(d, r)
            }}
            verify={(d, r) => void run(signal => verify(d, r.id, r.revision, undefined, signal))}
            suggestions={(d, value) => reviewSetting(d, { setSuggestions: value })}
            startupUpdates={(d, selected) => reviewSetting(d, {
              changes: [
                {
                  key: {
                    option: { case: 'startupUpdates', value: {} },
                  },
                  selected,
                },
              ],
            })}
          />
          <Show when={!isTauriApp()}>
            <p class={styles.metadata}>
              For the computer running this browser, run
              {' '}
              <code>leapmux setup</code>
              {' '}
              in a terminal.
            </p>
          </Show>
          <div class={styles.actions}>
            <button type="button" class="outline" disabled={busy()} onClick={status}>Refresh status</button>
            <button type="button" class="outline" onClick={earlier}>Earlier results</button>
          </div>
        </Match>
        <Match when={view() === 'choices'}>
          <h3>
            {mode() === SetupMode.CONFIGURE
              ? 'Choose tools'
              : 'Choose installed items to uninstall'}
          </h3>
          <fieldset class={styles.controls} disabled={busy()}>
            <SetupChoices
              task={task()}
              mode={mode()}
              hosts={inventories()}
              overrides={overrides()}
              onChange={(values) => {
                const host = inventories()[0]
                repairs = repairs.filter((repair) => {
                  const resource = host?.resources.find(r => r.id === repair.resourceId && r.revision === repair.revision)
                  return host && resource && includesResource(host, resource, {
                    ...task(),
                    ...values,
                  })
                })
                setOverrides(values)
              }}
            />
          </fieldset>
          <div class={styles.actions}>
            <button type="button" class="outline" onClick={cancel} disabled={busy()}>Cancel</button>
            <button type="button" disabled={busy() || !inventories().length} onClick={preview}>Review changes</button>
          </div>
        </Match>
        <Match when={view() === 'review'}>
          <SetupReview
            rows={review()}
            disabled={busy()}
            onRepair={repair}
            onEdit={() => enteredFromRepair
              ? cancel()
              : setView('choices')}
            onApply={apply}
          />
          <Show when={review().some(r => r.error)}><button type="button" class="outline" onClick={earlier}>Earlier results</button></Show>
        </Match>
        <Match when={view() === 'results'}>
          <SetupResults
            rows={results()}
            unapplied={skipped()}
            inspect={(entry, change) => void run(async (signal) => {
              const ds = await refreshDestinations(signal)
              const d = ds.find(host => host.route === entry.destination.route)
              if (!d?.inventory || d.error || (entry.destination.inventory && d.inventory.destinationId !== entry.destination.inventory.destinationId))
                throw new Error('Reconnect the reviewed destination before continuing.')
              setParentBatch(results().map(r => r.member))
              setSelection([d.route])
              const resource = d.inventory.resources.find(r => r.id === change?.resourceId)
              if (resource && change?.nextAction === SetupRecovery.REVIEW_EDIT) {
                repairs = []
                predecessors = []
                repair(d, resource)
              }
              else if (change?.nextAction === SetupRecovery.REVIEW_AGAIN) {
                edit(change.key?.option.case === 'cliDirectory'
                  ? SetupTool.COMMANDS
                  : change.key?.option.case === 'skillName' || change.key?.option.case === 'skillTarget'
                    ? SetupTool.SKILLS
                    : SetupTool.COMPLETION)
              }
              else {
                setOpenTool(change?.nextAction === SetupRecovery.RESOLVE_PROFILE
                  ? SetupTool.COMPLETION
                  : undefined)
                setView('status')
              }
            })}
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
              checkedReceipt(row.member, (await setupClient(row.member.workerId).retireSetup(row.member, { signal })).receipt)
              await showMembers(results().map(r => r.member), signal, ds)
            })}
            refresh={() => void run(async signal => showMembers(results().map(r => r.member), signal, await refreshDestinations(signal)))}
            history={earlier}
            status={status}
          />
          <Show when={parentBatch().length && !parentBatch().every(m => results().some(r => r.member.operationId === m.operationId))}>
            <button type="button" class="outline" onClick={() => openMembers(parentBatch())}>All destination results</button>
          </Show>

        </Match>
        <Match when={view() === 'history'}>
          <h3>Earlier results</h3>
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
                  <button type="button" class="outline" onClick={() => openMembers(b.destinations)}>
                    View results for
                    {' '}
                    {b.destinations.length}
                    {' '}
                    destinations
                  </button>
                  <ConfirmButton
                    class="ghost"
                    confirmLabel="Remove grouping from this browser?"
                    onClick={() => void run(async (signal) => {
                      const rows = await visitSetupDestinations(b.destinations, m => readMember(m, destinations(), signal))
                      if (!rows.every(hasFinished))
                        throw new Error('Resolve unfinished operations before clearing their batch history.')
                      await setupSession().forget(b)
                      earlier()
                    })}
                  >
                    Remove local grouping
                  </ConfirmButton>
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
          <button type="button" class="outline" onClick={earlier}>Refresh history</button>
          <button type="button" onClick={status}>Current status</button>
        </Match>
      </Switch>
      <Show when={dialog()}>{state => <RepairDialog destination={state().d} resource={state().r} decide={decide} onClose={closeDialog} />}</Show>
      <Show when={comparison()}>{diff => <pre class={styles.pre}>{diff()}</pre>}</Show>
    </div>
  )
}
