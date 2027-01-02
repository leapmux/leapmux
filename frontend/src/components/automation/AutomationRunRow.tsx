import type { Component } from 'solid-js'
import type { AutomationRun, AutomationRunFolder } from '~/generated/proto/leapmux/v1/automation_pb'
import type { AgentTab, Tab, TerminalTab } from '~/stores/tab.types'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleMinus from 'lucide-solid/icons/circle-minus'
import CircleQuestionMark from 'lucide-solid/icons/circle-question-mark'
import LoaderCircle from 'lucide-solid/icons/loader-circle'
import Pin from 'lucide-solid/icons/pin'
import Square from 'lucide-solid/icons/square'
import Terminal from 'lucide-solid/icons/terminal'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createMemo, createSignal, For, Match, Show, Switch } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { showInfoToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { elapsedText } from '~/lib/durationText'
import { showHiddenCharacters, showHiddenInCode, trimBlanks } from '~/lib/hiddenCharacters'
import { cleanPath, detectFlavor, relativeUnder } from '~/lib/paths'
import { stopRun } from './automationActions'
import * as styles from './automationRuns.css'
import { RunStartBadge } from './RunStartBadge'

const {
  STARTING,
  WORKING,
  FINISHED,
  STOPPED,
  FAILED,
  INTERRUPTED,
  SKIPPED,
  MISSED,
  CONDITION_NOT_MET,
  CONDITION_FAILED,
  TOO_FEW_CHANGES,
} = AutomationRunStatus

export function isNonRunStatus(status: AutomationRunStatus): boolean {
  return status === SKIPPED || status === MISSED || status === CONDITION_NOT_MET || status === CONDITION_FAILED || status === TOO_FEW_CHANGES
}

export function isActiveRunStatus(status: AutomationRunStatus): boolean {
  return status === STARTING || status === WORKING
}

function ensurePeriod(text: string): string {
  const trimmed = text.trim()
  if (!trimmed)
    return ''
  return /[.!?]$/.test(trimmed) ? trimmed : `${trimmed}.`
}

/**
 * Human-readable line for one kept worktree, scratch folder, or leftover branch.
 *
 * Deletion failures (`folder.deletionFailed`) stand on their own instead of sitting after "Its worktree stays: ".
 */
export function keptFolderLine(folder: AutomationRunFolder): string {
  const reason = ensurePeriod(showHiddenCharacters(folder.reason))
  if (folder.deletionFailed) {
    return folder.agentTitle
      ? `${showHiddenCharacters(folder.agentTitle)}: ${reason}`
      : reason
  }
  const kind = folder.scratch ? 'scratch folder' : 'worktree'
  if (folder.agentTitle)
    return `The ${kind} of “${showHiddenCharacters(folder.agentTitle)}” stays: ${reason}`
  return `Its ${kind} stays: ${reason}`
}

export function copyFolderMenuLabel(folder: AutomationRunFolder): string {
  if (folder.agentTitle)
    return `Copy Path of “${showHiddenCharacters(folder.agentTitle)}”`
  return folder.scratch ? 'Copy Path of the Scratch Folder' : 'Copy Path of the Worktree'
}

/** Transitive agents opened by `rootAgentId` via `spawnedByAgentId` across every online machine. */
export function collectOpenedAgents(
  rootAgentId: string,
  tabs: readonly Tab[],
  spawnedBy: (agentId: string) => string | undefined,
): AgentTab[] {
  if (!rootAgentId)
    return []
  const agents = tabs.filter((tab): tab is AgentTab => tab.type === TabType.AGENT)
  const seen = new Set<string>([rootAgentId])
  const queue = [rootAgentId]
  const found: AgentTab[] = []
  while (queue.length > 0) {
    const parentId = queue.shift()!
    for (const agent of agents) {
      if (spawnedBy(agent.id) === parentId && !seen.has(agent.id)) {
        seen.add(agent.id)
        found.push(agent)
        queue.push(agent.id)
      }
    }
  }
  return found
}

/** Whether any pinned folder path on the machine equals or sits inside `dir`. */
export function isDirPinned(dir: string, pinnedPaths: readonly string[]): boolean {
  if (!dir || pinnedPaths.length === 0)
    return false
  const flavor = detectFlavor(dir)
  const base = cleanPath(dir, flavor)
  return pinnedPaths.some(pin => pin !== '' && relativeUnder(cleanPath(pin, flavor), base, flavor) !== null)
}

export interface RunKeepInput {
  run: AutomationRun
  workerId: string
  workspaceId: string
  tabs: readonly Tab[]
  spawnedByAgentId?: ((agentId: string) => string | undefined) | undefined
  isFolderPinned?: ((workerId: string, dir: string) => boolean) | undefined
  /** True when the Automation creates a new worktree per run, false when it uses a shared folder, undefined when unknown. */
  ownWorktree?: boolean | undefined
}

export interface RunKeepState {
  ownTab: AgentTab | TerminalTab | undefined
  openedAgents: AgentTab[]
  ownTabPinned: boolean
  hasPinnedTab: boolean
  hasPinnedFolder: boolean
  inOtherWorkspace: boolean
  userWrote: boolean
  isKept: boolean
  reasons: string[]
}

function collectRunFolderPaths(
  ownTab: AgentTab | TerminalTab | undefined,
  localOpened: readonly AgentTab[],
  ownWorktree: boolean | undefined,
): string[] {
  const dirs: string[] = []
  const push = (dir: string | undefined) => {
    if (dir && !dirs.includes(dir))
      dirs.push(dir)
  }
  if (ownTab) {
    if (ownTab.scratchId) {
      push(ownTab.workingDir)
    }
    else if (ownWorktree !== false) {
      push(ownTab.gitToplevel)
      push(ownTab.workingDir)
    }
  }
  for (const agent of localOpened) {
    if (agent.scratchId) {
      push(agent.workingDir)
    }
    else if (ownWorktree !== false) {
      push(agent.gitToplevel)
      push(agent.workingDir)
    }
    else {
      if (agent.gitToplevel && agent.gitToplevel !== ownTab?.gitToplevel)
        push(agent.gitToplevel)
      if (agent.workingDir && ownTab?.workingDir && agent.workingDir !== ownTab.workingDir)
        push(agent.workingDir)
    }
  }
  return dirs
}

/** Determine whether cleanup leaves a run alone and list each reason in View B2 order. */
export function evaluateRunKeepState(input: RunKeepInput): RunKeepState {
  const ownTab = input.tabs.find((tab): tab is AgentTab | TerminalTab =>
    (tab.type === TabType.AGENT && tab.id === input.run.agentId)
    || (tab.type === TabType.TERMINAL && tab.id === input.run.terminalId))
  const openedAgents = collectOpenedAgents(input.run.agentId, input.tabs, id => input.spawnedByAgentId?.(id))
  const localOpened = openedAgents.filter(agent => !agent.workerId || agent.workerId === input.workerId)
  const localRunTabs: (AgentTab | TerminalTab)[] = ownTab ? [ownTab, ...localOpened] : localOpened

  const ownTabPinned = Boolean(ownTab?.pinned)
  const hasPinnedTab = localRunTabs.some(tab => Boolean(tab.pinned))
  const inOtherWorkspace = localRunTabs.some(tab => tab.workspaceId !== input.workspaceId)
  const hasPinnedFolder = input.isFolderPinned
    ? collectRunFolderPaths(ownTab, localOpened, input.ownWorktree).some(dir => input.isFolderPinned!(input.workerId, dir))
    : false
  const userWrote = Boolean(input.run.userWrote)

  const reasons: string[] = []
  if (hasPinnedTab)
    reasons.push('Stays: its tab is pinned.')
  if (hasPinnedFolder)
    reasons.push('Stays: its folder is pinned.')
  if (inOtherWorkspace)
    reasons.push('Stays: its tab is in another workspace.')
  if (userWrote)
    reasons.push('Stays: you wrote to its agent.')

  return {
    ownTab,
    openedAgents,
    ownTabPinned,
    hasPinnedTab,
    hasPinnedFolder,
    inOtherWorkspace,
    userWrote,
    isKept: hasPinnedTab || hasPinnedFolder || inOtherWorkspace || userWrote,
    reasons,
  }
}

function formatClock(date: Date): string {
  return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })
}

export function formatRunTime(date: Date, now: Date): string {
  const sameDay = date.getFullYear() === now.getFullYear() && date.getMonth() === now.getMonth() && date.getDate() === now.getDate()
  if (sameDay)
    return formatClock(date)
  const yesterday = new Date(now)
  yesterday.setDate(now.getDate() - 1)
  if (date.getFullYear() === yesterday.getFullYear() && date.getMonth() === yesterday.getMonth() && date.getDate() === yesterday.getDate())
    return `Yesterday, ${formatClock(date)}`
  return `${date.toLocaleDateString([], { month: 'short', day: 'numeric' })}, ${formatClock(date)}`
}

export function runStatusSummary(run: AutomationRun, now: Date): { text: string, tone: 'default' | 'warning' | 'danger' } {
  if (isActiveRunStatus(run.status) && run.waitsForUser)
    return { text: 'Waits for you', tone: 'warning' }

  const startMs = run.startedAt ? timestampDate(run.startedAt).getTime() : undefined
  const endMs = run.endedAt ? timestampDate(run.endedAt).getTime() : undefined
  const elapsed = startMs !== undefined
    ? elapsedText(Math.max(0, (endMs ?? now.getTime()) - startMs))
    : ''

  switch (run.status) {
    case STARTING:
      return { text: 'Starts', tone: 'default' }
    case WORKING:
      return { text: elapsed ? `Working for ${elapsed}` : 'Working', tone: 'default' }
    case FINISHED:
      return { text: elapsed ? `Finished in ${elapsed}` : 'Finished', tone: 'default' }
    case STOPPED:
      return { text: elapsed ? `Stopped after ${elapsed}` : 'Stopped', tone: 'danger' }
    case FAILED:
      return { text: elapsed ? `Failed after ${elapsed}` : 'Failed', tone: 'danger' }
    case INTERRUPTED:
      return { text: elapsed ? `Interrupted after ${elapsed}` : 'Interrupted', tone: 'danger' }
    case SKIPPED:
    case TOO_FEW_CHANGES:
      return { text: 'Skipped', tone: 'default' }
    case MISSED:
      return { text: 'Missed', tone: 'default' }
    case CONDITION_NOT_MET:
      return { text: 'Condition not met', tone: 'default' }
    case CONDITION_FAILED:
      return { text: 'Condition failed', tone: 'warning' }
    default:
      return { text: 'Unknown', tone: 'default' }
  }
}

function childAgentState(
  agent: AgentTab,
  hostWorkerId: string,
  activity: AgentActivityState | undefined,
): { label: string, tone: 'primary' | 'success' | 'warning' | 'danger' } {
  if (agent.workerId && agent.workerId !== hostWorkerId)
    return { label: 'goes on by itself', tone: 'primary' }
  if (activity === AgentActivityState.WAITING_FOR_USER)
    return { label: 'Waits for you', tone: 'warning' }
  if (activity === AgentActivityState.WORKING || agent.agentStatus === AgentStatus.STARTING)
    return { label: 'Working', tone: 'primary' }
  if (agent.agentStatus === AgentStatus.STARTUP_FAILED)
    return { label: 'Failed', tone: 'danger' }
  return { label: 'Finished', tone: 'success' }
}

export interface AutomationRunRowProps {
  run: AutomationRun
  selected?: boolean
  workerId: string
  workspaceId: string
  tabs: readonly Tab[]
  spawnedByAgentId?: ((agentId: string) => string | undefined) | undefined
  agentActivity?: ((agentId: string) => AgentActivityState | undefined) | undefined
  isFolderPinned?: ((workerId: string, dir: string) => boolean) | undefined
  ownWorktree?: boolean | undefined
  now: Date
  onOpenTab: (tabId: string) => void
  onTogglePin?: ((tab: Tab) => void) | undefined
}

export const AutomationRunRow: Component<AutomationRunRowProps> = (props) => {
  const [expanded, setExpanded] = createSignal(false)
  const [stopping, setStopping] = createSignal(false)

  const nonRun = () => isNonRunStatus(props.run.status)
  const active = () => isActiveRunStatus(props.run.status)
  const keepState = createMemo(() => evaluateRunKeepState({
    run: props.run,
    workerId: props.workerId,
    workspaceId: props.workspaceId,
    tabs: props.tabs,
    spawnedByAgentId: props.spawnedByAgentId,
    isFolderPinned: props.isFolderPinned,
    ownWorktree: props.ownWorktree,
  }))
  const ownTab = () => keepState().ownTab
  const openedAgents = () => keepState().openedAgents
  const isPinned = () => keepState().hasPinnedTab

  const summary = () => runStatusSummary(props.run, props.now)
  const statusTooltip = (): string | undefined => {
    if (props.run.userWrote)
      return 'You wrote to its agent, so no time limit stops it.'
    if (props.run.status === FINISHED && props.run.programOpen) {
      return props.run.deadline
        ? `Its program closes at ${formatClock(timestampDate(props.run.deadline))}.`
        : 'Its program is still open.'
    }
    return undefined
  }

  const stayReasons = () => keepState().reasons

  const hasDiff = () => props.run.addedLines > 0 || props.run.deletedLines > 0
  const hasMenu = () => Boolean((ownTab() && props.onTogglePin) || props.run.keptFolders.length > 0)

  const displayBody = () => {
    if (props.run.lastReply)
      return showHiddenCharacters(trimBlanks(props.run.lastReply))
    if (props.run.failure)
      return showHiddenCharacters(trimBlanks(props.run.failure))
    return ''
  }

  const outputText = () => showHiddenCharacters(trimBlanks(props.run.text))
  const outputHasMore = () => {
    const text = outputText()
    return text.split('\n').length > 3 || text.length > 260
  }

  const metaDescription = (): { time: string, text: string } => {
    const started = props.run.startedAt ? timestampDate(props.run.startedAt) : undefined
    const ended = props.run.endedAt ? timestampDate(props.run.endedAt) : undefined
    const isRepeat = nonRun() && started && ended && ended.getTime() > started.getTime()
    if (isRepeat && started && ended) {
      return {
        time: formatRunTime(ended, props.now),
        text: `Asked again · the problem is there since ${formatRunTime(started, props.now)}`,
      }
    }
    const when = started ? formatRunTime(started, props.now) : ''
    if (props.run.plannedAt)
      return { time: when, text: `Planned for ${formatClock(timestampDate(props.run.plannedAt))}` }
    if (props.run.exitCode !== undefined)
      return { time: when, text: 'The check found a problem' }
    if (props.run.eventId === '')
      return { time: when, text: props.run.text ? 'You started it with this text' : 'You started it' }
    return { time: when, text: '' }
  }

  const handleStop = async () => {
    setStopping(true)
    try {
      await stopRun(props.workerId, props.run.runId)
    }
    finally {
      setStopping(false)
    }
  }

  const handleCopyPath = async (folder: AutomationRunFolder) => {
    await copyTextToClipboard(folder.path)
    showInfoToast('Path copied to clipboard')
  }

  const statusNode = () => {
    const s = summary()
    const cls = s.tone === 'warning'
      ? styles.statusWarning
      : s.tone === 'danger'
        ? styles.statusDanger
        : styles.statusText
    const tip = statusTooltip()
    return tip
      ? <Tooltip text={tip} showWhen="always"><span class={cls} data-testid="automation-run-status">{s.text}</span></Tooltip>
      : <span class={cls} data-testid="automation-run-status">{s.text}</span>
  }

  return (
    <div class={styles.card} aria-current={props.selected || undefined} data-testid={`automation-run-row-${props.run.runId}`}>
      <div class={styles.cardHeader}>
        <Switch fallback={<span class={styles.iconMuted}><Icon icon={CircleMinus} size="sm" /></span>}>
          <Match when={active() && props.run.waitsForUser}>
            <span class={styles.iconWarning}><Icon icon={CircleQuestionMark} size="sm" /></span>
          </Match>
          <Match when={active()}>
            <span class={styles.iconPrimary}><Icon icon={LoaderCircle} size="sm" /></span>
          </Match>
          <Match when={props.run.status === FINISHED}>
            <span class={styles.iconSuccess}><Icon icon={CircleCheck} size="sm" /></span>
          </Match>
          <Match when={props.run.status === STOPPED || props.run.status === FAILED || props.run.status === INTERRUPTED}>
            <span class={styles.iconDanger}><Icon icon={Square} size="sm" /></span>
          </Match>
          <Match when={props.run.status === CONDITION_FAILED}>
            <span class={styles.iconWarning}><Icon icon={TriangleExclamationPoint} size="sm" /></span>
          </Match>
        </Switch>
        <span class={styles.cardTitle}>{showHiddenCharacters(props.run.title || 'Run Now')}</span>
        {statusNode()}
        <span class={styles.spacer} />
        <Show when={hasDiff()}>
          <span class={styles.diffStat}>
            <span class={styles.diffAdded}>{`+${props.run.addedLines}`}</span>
            <span class={styles.diffDeleted}>{`−${props.run.deletedLines}`}</span>
          </span>
        </Show>
        <div class={styles.cardControls}>
          <Show when={!nonRun() && props.run.startedAt}>
            {start => <RunStartBadge timestamp={timestampDate(start()).getTime()} />}
          </Show>
          <Show when={isPinned()}>
            <Tooltip text="Pinned" showWhen="always"><span class={styles.iconMuted} data-testid="automation-run-pin"><Icon icon={Pin} size="xs" /></span></Tooltip>
          </Show>
          <Show when={active()}>
            <button
              type="button"
              class="outline small"
              disabled={stopping()}
              onClick={() => void handleStop()}
            >
              Stop
            </button>
          </Show>
          <Show when={!nonRun()}>
            <Show
              when={props.run.agentId || props.run.terminalId}
              fallback={<span class={styles.statusText}>Tab closed</span>}
            >
              {tabId => (
                <button
                  type="button"
                  class="outline small"
                  onClick={() => props.onOpenTab(tabId())}
                >
                  Open
                </button>
              )}
            </Show>
          </Show>
          <Show when={hasMenu()}>
            <DropdownMenu
              trigger={moreHorizontalTrigger({ 'data-testid': `automation-run-menu-${props.run.runId}`, 'title': 'More Actions' })}
              data-testid={`automation-run-menu-items-${props.run.runId}`}
            >
              <Show when={ownTab() && props.onTogglePin}>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => ownTab() && props.onTogglePin?.(ownTab()!)}
                >
                  {keepState().ownTabPinned ? 'Unpin Tab' : 'Pin Tab'}
                </button>
              </Show>
              <For each={props.run.keptFolders}>
                {folder => (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => void handleCopyPath(folder)}
                  >
                    {copyFolderMenuLabel(folder)}
                  </button>
                )}
              </For>
            </DropdownMenu>
          </Show>
        </div>
      </div>

      <Show when={props.run.terminal}>
        {term => (
          <div class={styles.commandLine}>
            <Icon icon={Terminal} size="sm" />
            <code>{showHiddenInCode(term().command)}</code>
            <Show when={props.run.commandExitCode !== undefined}>
              <span class={styles.statusText} classList={{ [styles.statusDanger]: props.run.commandExitCode !== 0 }}>
                {`Exit code ${props.run.commandExitCode}`}
              </span>
            </Show>
          </div>
        )}
      </Show>
      <Show when={displayBody()}>
        {text => props.run.lastReply
          ? <MarkdownText text={text()} nonInteractive />
          : <p class={styles.plainBody}>{text()}</p>}
      </Show>

      <Show when={props.run.notice}>
        {notice => <p class={styles.detailLine}>{showHiddenCharacters(notice())}</p>}
      </Show>

      <For each={stayReasons()}>
        {reason => <p class={styles.detailLine}>{reason}</p>}
      </For>

      <For each={props.run.keptFolders}>
        {folder => (
          <Tooltip text={folder.path} showWhen="always">
            <p class={styles.detailLine} data-testid="automation-kept-folder">{keptFolderLine(folder)}</p>
          </Tooltip>
        )}
      </For>

      <Show when={metaDescription().time || metaDescription().text}>
        <div class={styles.metaLine}>
          <Show when={metaDescription().time}>
            {time => <span class={styles.metaTime}>{time()}</span>}
          </Show>
          <Show when={metaDescription().text}>
            {text => <span>{text()}</span>}
          </Show>
        </div>
      </Show>

      <Show when={outputText()}>
        {text => (
          <>
            <pre class={expanded() ? styles.outputBox : styles.outputClamped}>{text()}</pre>
            <Show when={outputHasMore()}>
              <button type="button" class={styles.linkButton} onClick={() => setExpanded(prev => !prev)}>
                {expanded() ? 'Show Less' : 'Show All'}
              </button>
            </Show>
          </>
        )}
      </Show>

      <Show when={openedAgents().length > 0}>
        <div class={styles.childrenSection} data-testid="automation-run-children">
          <span class={styles.sectionLabel}>Agents that it opened</span>
          <For each={openedAgents()}>
            {(child) => {
              const state = () => childAgentState(child, props.workerId, props.agentActivity?.(child.id))
              const otherWorker = () => Boolean(child.workerId && child.workerId !== props.workerId)
              return (
                <div class={styles.childRow}>
                  <Switch fallback={<span class={styles.iconSuccess}><Icon icon={CircleCheck} size="xs" /></span>}>
                    <Match when={state().tone === 'primary'}>
                      <span class={styles.iconPrimary}><Icon icon={LoaderCircle} size="xs" /></span>
                    </Match>
                    <Match when={state().tone === 'warning'}>
                      <span class={styles.iconWarning}><Icon icon={CircleQuestionMark} size="xs" /></span>
                    </Match>
                    <Match when={state().tone === 'danger'}>
                      <span class={styles.iconDanger}><Icon icon={Square} size="xs" /></span>
                    </Match>
                  </Switch>
                  <Show when={otherWorker() && child.workerId}>
                    {wid => <WorkerIcon workerId={wid()} size="xs" />}
                  </Show>
                  <span class={styles.childTitle}>{showHiddenCharacters(child.title || 'Agent')}</span>
                  <span class={styles.childState}>{state().label}</span>
                </div>
              )
            }}
          </For>
        </div>
      </Show>
    </div>
  )
}
