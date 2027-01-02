import type { Component } from 'solid-js'
import type { AutomationRef } from './automationShell'
import type { AutomationRun } from '~/generated/proto/leapmux/v1/automation_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import Zap from 'lucide-solid/icons/zap'
import { createEffect, createMemo, createSignal, For, on, Show, useContext } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { Dialog } from '~/components/common/Dialog'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { machineName } from '~/components/memory/memoryNames'
import { AUTOMATION } from '~/generated/contracts/automations'
import { AutomationPauseReason, AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { elapsedText } from '~/lib/durationText'
import { showHiddenCharacters, showHiddenInCode, trimBlanks } from '~/lib/hiddenCharacters'
import { pluralize } from '~/lib/plural'
import { automationsStore } from '~/stores/automations.store'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { dangerMenuItem } from '~/styles/shared.css'
import {
  deleteAutomation,
  exportAutomation,
  folderRefusal,
  NO_RUN_IN_THE_WAY,
  offlineText,
  pauseAutomation,
  readRunsContext,
  resumeAutomation,
  retryEvent,
  runNow,
  runNowRefusal,
} from './automationActions'
import { AutomationRunRow, evaluateRunKeepState, isDirPinned } from './AutomationRunRow'
import * as styles from './automationRuns.css'
import {
  automationSettingsVersion,
  automationShell,
  automationWorkspaceActions,
  editAutomation,
  openAutomationDialog,
  openAutomationRunsSetting,
  refOf,
} from './automationShell'
import { automationClock, eventStartText, isPaused, nextStartLine } from './automationState'

const PAGE_SIZE = 50

export interface AutomationRunsDialogProps {
  automation: AutomationRef
  onClose: () => void
}

function repoShortName(repositoryKey: string): string {
  if (!repositoryKey)
    return ''
  const parts = repositoryKey.split('/')
  return parts[parts.length - 1] || repositoryKey
}

export const AutomationRunsDialog: Component<AutomationRunsDialogProps> = (props) => {
  const [runs, setRuns] = createSignal<AutomationRun[]>([])
  const [hasMore, setHasMore] = createSignal(false)
  const [loading, setLoading] = createSignal(true)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [loadError, setLoadError] = createSignal<string>()
  const [keepRuns, setKeepRuns] = createSignal<number | undefined>(undefined)
  const [inTheWay, setInTheWay] = createSignal(NO_RUN_IN_THE_WAY)
  const [ownWorktree, setOwnWorktree] = createSignal<boolean | undefined>(undefined)
  const [retryingId, setRetryingId] = createSignal<string | undefined>(undefined)
  const checkoutPins = useContext(CheckoutPinsContext)

  automationClock.subscribe()
  const now = () => {
    automationClock.tick()
    return new Date()
  }

  const known = () => automationsStore.find(props.automation.automationId)
  const automation = () => known()?.automation
  const isOnline = () => known()?.online ?? false
  const workerId = () => known()?.workerId ?? props.automation.workerId
  const workspaceId = () => automation()?.workspaceId ?? props.automation.workspaceId
  const title = () => automation()?.name || props.automation.name
  const currentRef = (): AutomationRef => ({
    automationId: props.automation.automationId,
    workerId: workerId(),
    workspaceId: workspaceId(),
    name: title(),
  })

  const workerName = () => machineName(workerId())
  const paused = () => {
    const a = automation()
    return a !== undefined && isPaused(a)
  }
  const family = () => automationsStore.familyOf(props.automation.automationId)
  const shell = () => automationShell()
  const allTabs = () => shell()?.listTabs?.() ?? []
  const isFolderPinned = (wId: string, dir: string): boolean => {
    const fromShell = shell()?.isFolderPinned
    if (fromShell)
      return fromShell(wId, dir)
    return checkoutPins
      ? isDirPinned(dir, checkoutPins.pinnedPathsForWorker(wId))
      : false
  }

  const runsVersion = () => automationsStore.runsVersion(workerId(), props.automation.automationId)
  const settingsVersion = () => automationSettingsVersion(workerId())

  let fetchSeq = 0
  const loadFirstPage = async () => {
    if (!isOnline()) {
      setLoading(false)
      setLoadError(undefined)
      return
    }
    const seq = ++fetchSeq
    if (runs().length === 0)
      setLoading(true)
    setLoadError(undefined)
    try {
      const [listResp, ctx] = await Promise.all([
        workerAutomation.listAutomationRuns(workerId(), {
          automationId: props.automation.automationId,
          pageSize: PAGE_SIZE,
        }),
        readRunsContext(currentRef()).catch(() => undefined),
      ])
      if (seq !== fetchSeq)
        return
      setRuns(listResp.runs)
      setHasMore(listResp.hasMore)
      setInTheWay(ctx?.inTheWay ?? NO_RUN_IN_THE_WAY)
      setOwnWorktree(ctx?.ownWorktree)
    }
    catch (err) {
      if (seq !== fetchSeq)
        return
      setLoadError(err instanceof Error ? err.message : 'The runs did not load.')
    }
    finally {
      if (seq === fetchSeq)
        setLoading(false)
    }
  }

  const loadSettings = async () => {
    if (!isOnline())
      return
    try {
      const { settings } = await workerAutomation.getAutomationSettings(workerId(), {})
      setKeepRuns(settings?.keepRuns ?? AUTOMATION.keepRuns.default)
    }
    catch {
      // Keep the last known value when settings cannot be read.
    }
  }

  createEffect(on(
    () => props.automation.automationId,
    () => setOwnWorktree(undefined),
    { defer: true },
  ))

  createEffect(on(
    () => [props.automation.automationId, workerId(), isOnline(), runsVersion()] as const,
    () => void loadFirstPage(),
  ))

  createEffect(on(
    () => [workerId(), isOnline(), settingsVersion()] as const,
    () => void loadSettings(),
  ))

  createEffect(on(
    () => [workerId(), isOnline()] as const,
    ([wId, online]) => {
      if (!online)
        return
      const resolve = shell()?.resolveWorkerPins
      if (resolve)
        resolve(wId)
      else
        checkoutPins?.resolveWorkerPins(wId)
    },
  ))

  const handleLoadMore = async () => {
    const last = runs()[runs().length - 1]
    if (!last || loadingMore())
      return
    setLoadingMore(true)
    try {
      const resp = await workerAutomation.listAutomationRuns(workerId(), {
        automationId: props.automation.automationId,
        beforeRunId: last.runId,
        pageSize: PAGE_SIZE,
      })
      setRuns(prev => [...prev, ...resp.runs])
      setHasMore(resp.hasMore)
    }
    finally {
      setLoadingMore(false)
    }
  }

  const failingChecks = createMemo(() =>
    (automation()?.events ?? []).filter(event => event.kind.case === 'check' && event.failure),
  )
  const pausedChecks = createMemo(() =>
    (automation()?.events ?? []).filter(event => event.kind.case === 'check' && event.pausedSince),
  )

  const extraKeptCount = createMemo(() => {
    const limit = keepRuns()
    if (!limit || limit <= 0)
      return 0
    const tabs = allTabs()
    const wId = workerId()
    const wsId = workspaceId()
    const spawnedBy = shell()?.spawnedByAgentId
    const worktree = ownWorktree()
    return runs().filter(run =>
      run.status === AutomationRunStatus.FINISHED
      && Boolean(run.agentId || run.terminalId)
      && evaluateRunKeepState({
        run,
        workerId: wId,
        workspaceId: wsId,
        tabs,
        spawnedByAgentId: spawnedBy,
        isFolderPinned,
        ownWorktree: worktree,
      }).isKept,
    ).length
  })

  const creatorText = () => {
    const actor = automation()?.createdBy
    return actor ? `created by ${actor.title || 'an agent'}` : 'created by you'
  }

  const nextLine = () => {
    const a = automation()
    if (!a || isPaused(a))
      return undefined
    return nextStartLine(a, now())
  }

  const offline = () => isOnline() ? undefined : offlineText(workerId())
  const runNowReason = () => offline() ?? runNowRefusal(inTheWay())
  const runTextReason = () => offline() ?? folderRefusal(inTheWay())

  const handleRetry = async (eventId: string) => {
    setRetryingId(eventId)
    try {
      await retryEvent(currentRef(), eventId)
    }
    finally {
      setRetryingId(undefined)
    }
  }

  const handleDelete = async () => {
    const deleted = await deleteAutomation(currentRef())
    if (deleted)
      props.onClose()
  }

  const workspacePinned = () => shell()?.isWorkspacePinned?.(workspaceId()) ?? false
  const isArchived = () => automation()?.pauseReason === AutomationPauseReason.WORKSPACE_ARCHIVED || (shell()?.isWorkspaceArchived?.(workspaceId()) ?? false)
  const renameWorkspace = () => shell()?.renameWorkspace ?? automationWorkspaceActions()?.renameWorkspace
  const setWorkspacePinned = () => shell()?.setWorkspacePinned ?? automationWorkspaceActions()?.setWorkspacePinned
  const archiveWorkspace = () => shell()?.archiveWorkspace ?? automationWorkspaceActions()?.archiveWorkspace

  const footerSummary = (): string | undefined => {
    const limit = keepRuns()
    if (limit === undefined)
      return undefined
    const base = limit === 0
      ? `Keeps every finished run of each Automation on ${workerName()}.`
      : `Keeps the last ${limit} finished runs of each Automation on ${workerName()}.`
    const extra = extraKeptCount()
    if (extra <= 0)
      return base
    const more = extra === 1 ? '1 more stays here' : `${extra} more stay here`
    return `${base} ${more}, because you pinned a tab or wrote to the agent.`
  }

  return (
    <Dialog
      title={showHiddenCharacters(title())}
      class={styles.runsDialog}
      onClose={props.onClose}
    >
      <section>
        <div class={styles.subheader}>
          <div class={styles.subheaderMeta}>
            <Show when={(automation()?.events.length ?? 0) > 0}>
              <span class={styles.subheaderEvents}>
                {automation()!.events.map(e => showHiddenCharacters(e.title || eventStartText(e))).join(', ')}
              </span>
            </Show>
            <span class={styles.subheaderDetails}>
              <Show when={automation()?.repositoryKey}>
                {key => <span>{`${repoShortName(key())} on`}</span>}
              </Show>
              <WorkerIcon workerId={workerId()} size="xs" />
              <span>{workerName()}</span>
              <span>·</span>
              <span>{creatorText()}</span>
              <Show when={nextLine()}>
                {next => (
                  <>
                    <span>·</span>
                    <span>{next()}</span>
                  </>
                )}
              </Show>
            </span>
          </div>

          <div class={styles.headerActions}>
            <Show when={!isArchived()}>
              <Tooltip text={offline()} showWhen="always">
                <button
                  type="button"
                  class="outline small"
                  disabled={offline() !== undefined}
                  onClick={() => {
                    props.onClose()
                    editAutomation(currentRef())
                  }}
                >
                  Edit…
                </button>
              </Tooltip>
              <Tooltip text={offline()} showWhen="always">
                <button
                  type="button"
                  class="outline small"
                  disabled={offline() !== undefined}
                  onClick={() => void (paused() ? resumeAutomation : pauseAutomation)(currentRef())}
                >
                  {paused() ? 'Resume' : 'Pause'}
                </button>
              </Tooltip>
              <Tooltip text={runNowReason()} showWhen="always">
                <button
                  type="button"
                  class="small"
                  disabled={runNowReason() !== undefined}
                  onClick={() => void runNow(currentRef())}
                >
                  Run Now
                </button>
              </Tooltip>
            </Show>
            <DropdownMenu
              trigger={moreHorizontalTrigger({ 'data-testid': 'automation-runs-header-menu', 'title': 'More Actions' })}
              data-testid="automation-runs-header-menu-items"
            >
              <Show when={!isArchived() && !automation()?.terminal}>
                <DisabledReasonMenuItem
                  reason={runTextReason()}
                  onClick={() => openAutomationDialog({ kind: 'text', automation: currentRef() })}
                >
                  Run Now with Text…
                </DisabledReasonMenuItem>
              </Show>
              <DisabledReasonMenuItem
                reason={offline()}
                onClick={() => void exportAutomation(currentRef())}
              >
                Export…
              </DisabledReasonMenuItem>
              <Show when={!isArchived() && renameWorkspace()}>
                {rename => (
                  <DisabledReasonMenuItem
                    reason={offline()}
                    onClick={() => {
                      props.onClose()
                      rename()(workspaceId())
                    }}
                  >
                    Rename
                  </DisabledReasonMenuItem>
                )}
              </Show>
              <Show when={!isArchived() && setWorkspacePinned()}>
                {pin => (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => pin()(workspaceId(), !workspacePinned())}
                  >
                    {workspacePinned() ? 'Unpin Workspace' : 'Pin Workspace'}
                  </button>
                )}
              </Show>
              <Show when={!isArchived() && archiveWorkspace()}>
                {archive => (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      archive()(workspaceId())
                      props.onClose()
                    }}
                  >
                    Archive
                  </button>
                )}
              </Show>
              <hr />
              <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => void handleDelete()}>
                Delete Automation…
              </button>
            </DropdownMenu>
          </div>
        </div>

        <div class={styles.bannerStack}>
          <Show when={!isOnline()}>
            <div class={styles.banner} role="status" data-testid="automation-runs-offline">
              <span>{`${workerName()} is offline, so this Automation does not run. You see its runs when the machine is back.`}</span>
            </div>
          </Show>

          <Show when={automation()?.condition?.failure}>
            {(failure) => {
              const cond = () => automation()!.condition!
              const since = () => cond().failingSince ? elapsedText(Math.max(0, now().getTime() - timestampDate(cond().failingSince!).getTime())) : ''
              return (
                <div class={styles.banner} role="alert" data-testid="automation-runs-condition-banner">
                  <div class={styles.bannerRow}>
                    <span class={styles.iconWarning}><Icon icon={TriangleExclamationPoint} size="sm" /></span>
                    <span class={styles.bannerTitle}>The condition fails, so no run starts</span>
                    <Show when={since()}>
                      {forTime => <span class={styles.bannerMeta}>{`for ${forTime()}`}</span>}
                    </Show>
                  </div>
                  <pre class={styles.bannerOutput}>{showHiddenInCode(trimBlanks(failure()))}</pre>
                  <div class={styles.bannerFooter}>
                    <span class={styles.bannerHint}>{`It stopped ${pluralize(cond().stoppedEvents, 'run')}.`}</span>
                    <button
                      type="button"
                      class="outline small"
                      disabled={!isOnline() || isArchived()}
                      onClick={() => {
                        props.onClose()
                        editAutomation(currentRef())
                      }}
                    >
                      Edit…
                    </button>
                    <button
                      type="button"
                      class="small"
                      disabled={!isOnline() || isArchived() || retryingId() === ''}
                      onClick={() => void handleRetry('')}
                    >
                      Try Again
                    </button>
                  </div>
                </div>
              )
            }}
          </Show>

          <For each={failingChecks()}>
            {(event) => {
              const since = () => event.failingSince ? elapsedText(Math.max(0, now().getTime() - timestampDate(event.failingSince).getTime())) : ''
              const label = () => showHiddenCharacters(event.title || eventStartText(event))
              return (
                <div class={styles.banner} role="alert" data-testid={`automation-runs-check-banner-${event.eventId}`}>
                  <div class={styles.bannerRow}>
                    <span class={styles.iconWarning}><Icon icon={TriangleExclamationPoint} size="sm" /></span>
                    <span class={styles.bannerTitle}>{`The check “${label()}” fails`}</span>
                    <Show when={since()}>
                      {forTime => <span class={styles.bannerMeta}>{`for ${forTime()}`}</span>}
                    </Show>
                  </div>
                  <pre class={styles.bannerOutput}>{showHiddenInCode(trimBlanks(event.failure))}</pre>
                  <div class={styles.bannerFooter}>
                    <span class={styles.bannerHint}>It starts no run until it works again.</span>
                    <button
                      type="button"
                      class="outline small"
                      disabled={!isOnline() || isArchived()}
                      onClick={() => {
                        props.onClose()
                        editAutomation(currentRef())
                      }}
                    >
                      Edit Check…
                    </button>
                    <button
                      type="button"
                      class="small"
                      disabled={!isOnline() || isArchived() || retryingId() === event.eventId}
                      onClick={() => void handleRetry(event.eventId)}
                    >
                      Try Again
                    </button>
                  </div>
                </div>
              )
            }}
          </For>

          <For each={pausedChecks()}>
            {(event) => {
              const label = () => showHiddenCharacters(event.title || eventStartText(event))
              return (
                <div class={styles.banner} role="status" data-testid={`automation-runs-paused-check-${event.eventId}`}>
                  <div class={styles.bannerRow}>
                    <span class={styles.bannerHint}>
                      {`3 runs did not solve “${label()}”. LeapMux starts no new run for it until you resume it, or until the check finds no problem.`}
                    </span>
                    <button
                      type="button"
                      class="small"
                      disabled={!isOnline() || isArchived() || retryingId() === event.eventId}
                      onClick={() => void handleRetry(event.eventId)}
                    >
                      Resume
                    </button>
                  </div>
                </div>
              )
            }}
          </For>

          <Show when={automation()?.pauseReason === AutomationPauseReason.RUNS_FAILED}>
            <div class={styles.banner} role="alert" data-testid="automation-runs-three-failures">
              <div class={styles.bannerRow}>
                <span class={styles.bannerHint}>Paused, because 3 runs in a row failed.</span>
                <button
                  type="button"
                  class="small"
                  disabled={offline() !== undefined || isArchived()}
                  onClick={() => void resumeAutomation(currentRef())}
                >
                  Resume
                </button>
              </div>
            </div>
          </Show>
        </div>

        <Show when={family().length > 0}>
          <div class={styles.section} data-testid="automation-runs-family">
            <span class={styles.sectionLabel}>Created by its runs</span>
            <div class={styles.list}>
              <For each={family()}>
                {(member) => {
                  const memberSubtitle = () => isPaused(member.automation)
                    ? 'Paused'
                    : member.automation.events.map(eventStartText).join(', ')
                  return (
                    <div class={styles.card}>
                      <div class={styles.cardHeader}>
                        <span class={styles.iconPrimary}><Icon icon={Zap} size="xs" /></span>
                        <Show when={member.workerId !== workerId()}>
                          <WorkerIcon workerId={member.workerId} size="xs" />
                        </Show>
                        <span class={styles.cardTitle}>{showHiddenCharacters(member.automation.name)}</span>
                        <span class={styles.statusText}>{memberSubtitle()}</span>
                        <span class={styles.spacer} />
                        <button
                          type="button"
                          class="outline small"
                          onClick={() => openAutomationDialog({ kind: 'runs', automation: refOf(member) })}
                        >
                          Show
                        </button>
                      </div>
                    </div>
                  )
                }}
              </For>
            </div>
          </div>
        </Show>

        <Show when={isOnline()}>
          <Show
            when={!loading()}
            fallback={(
              <div class={styles.loadingBox} data-testid="automation-runs-loading">
                <Spinner size="sm" />
                <span>Loading the runs…</span>
              </div>
            )}
          >
            <Show
              when={!loadError()}
              fallback={(
                <div class={styles.banner} role="alert" data-testid="automation-runs-error">
                  <div class={styles.bannerRow}>
                    <span class={styles.bannerHint}>The runs did not load.</span>
                    <button type="button" class="outline small" onClick={() => void loadFirstPage()}>Retry</button>
                  </div>
                </div>
              )}
            >
              <Show
                when={runs().length > 0}
                fallback={(
                  <div class={styles.emptyBox} data-testid="automation-runs-empty">
                    <span class={styles.emptyTitle}>No runs yet</span>
                    <span class={styles.emptyHint}>
                      {nextLine() ? `${nextLine()}. You can also start one now.` : 'You can also start one now.'}
                    </span>
                  </div>
                )}
              >
                <div class={styles.list} data-testid="automation-runs-list">
                  <For each={runs()}>
                    {run => (
                      <AutomationRunRow
                        run={run}
                        workerId={workerId()}
                        workspaceId={workspaceId()}
                        tabs={allTabs()}
                        spawnedByAgentId={shell()?.spawnedByAgentId}
                        agentActivity={shell()?.agentActivity}
                        isFolderPinned={isFolderPinned}
                        ownWorktree={ownWorktree()}
                        now={now()}
                        onOpenTab={(tabId) => {
                          shell()?.openRun([tabId], workspaceId())
                          props.onClose()
                        }}
                        onTogglePin={shell()?.toggleTabPin}
                      />
                    )}
                  </For>
                </div>
                <Show when={hasMore()}>
                  <div class={styles.showMoreWrap}>
                    <button
                      type="button"
                      class="outline small"
                      disabled={loadingMore()}
                      onClick={() => void handleLoadMore()}
                    >
                      Show More
                    </button>
                  </div>
                </Show>
              </Show>
            </Show>
          </Show>
        </Show>
      </section>
      <Show when={isOnline() && footerSummary()}>
        {summaryText => (
          <footer class={styles.footerRow} data-testid="automation-runs-footer">
            <span class={styles.footerText}>{summaryText()}</span>
            <button
              type="button"
              class="outline small"
              onClick={() => openAutomationRunsSetting(workerId())}
            >
              Change…
            </button>
          </footer>
        )}
      </Show>
    </Dialog>
  )
}
