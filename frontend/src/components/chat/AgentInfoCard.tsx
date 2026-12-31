import type { ModelContextWindow } from './settingsGroups'
import type { AgentInfo, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AutoCompactInfo, ContextUsageInfo } from '~/models/agentSession'
import type { AgentSessionInfo } from '~/stores/agentSession.store'
import type { RepoGitView } from '~/stores/repoGit'
import type { TabDetails } from '~/stores/tab.helpers'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Icon } from '~/components/common/Icon'
import { PathTail } from '~/components/common/PathTail'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { workingTreeBranchRowLabel, WorkingTreeIcon } from '~/components/common/WorkingTree'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
import { useCopyButton } from '~/hooks/useCopyButton'
import { basename, tildify } from '~/lib/paths'
import { formatCountdown, formatResetTimestamp, getResetsAt, pickUrgentRateLimit, rateLimitPopoverLabel, rateLimitSummaryParts } from '~/lib/rateLimitUtils'
import { hasDiffStats } from '~/stores/repoGit'
import { AgentMemoryRows } from './AgentMemoryRows'
import * as styles from './ChatView.css'
import { pluginFor } from './providers/registry'
import { formatTokenCount } from './rendererUtils'
import { OPTION_ID_MODEL, optionGroup, selectedModelContextWindow } from './settingsGroups'
import { computePercentage, contextSize, resolveContextWindow, statedContextWindow } from './widgets/ContextUsageGrid'

export interface AgentInfoCardProps {
  // These three arrive as reactive getters that resolve through to undefined
  // while the panel loads (agent not focused yet, session info not fetched yet);
  // a getter cannot omit a key, so `undefined` is the live "absent for now"
  // state here rather than an invalid construction.
  agent?: AgentInfo | undefined
  agentSessionInfo?: AgentSessionInfo | undefined
  tabDetails?: TabDetails | undefined
  /** Branch label from {@link repoGitView}. */
  branchName?: string | undefined
  /** Git flags and ahead/behind from {@link repoGitView}. */
  gitView?: RepoGitView
  /**
   * The agent's worker home directory, for the tilde-compressed paths below.
   *
   * A PROP, because `AgentInfo` carries no home directory: a worker reports
   * its own once, through GetWorkerSystemInfo, and the panel above reads the
   * worker store and passes the answer down.
   */
  homeDir?: string
  /**
   * The name of the agent's worker, for the Worker row. The same source as
   * `homeDir`: `AgentInfo` carries no worker name. Empty or absent hides the
   * row, as the store holds no info for the worker yet.
   */
  workerName?: string
  onPreviousAttempt?: ((agentId: string) => void) | undefined
}

export function formatAgentSessionIdForDisplay(agentProvider: AgentProvider | undefined, sessionId: string): string {
  if (!pluginFor(agentProvider)?.session?.sessionIdIsFilePath)
    return sessionId

  const tail = basename(sessionId) || sessionId
  return tail.endsWith('.jsonl')
    ? tail.slice(0, -'.jsonl'.length)
    : tail
}

function CopyButton(props: { getText: () => string | undefined, title: string, testId?: string }) {
  const { copied, copy: handleCopy } = useCopyButton(() => props.getText())
  return (
    <Tooltip text={props.title} ariaLabel>
      <button
        type="button"
        class={styles.infoCopyButton}
        onClick={handleCopy}
        data-testid={props.testId}
      >
        <Show when={copied()} fallback={<Icon icon={Copy} size="xs" />}>
          <Icon icon={Check} size="xs" />
        </Show>
      </button>
    </Tooltip>
  )
}

/** The Context row of the card: the token count, what it is measured against, and the percentage. */
function contextRowText(usage: ContextUsageInfo, modelWindow: ModelContextWindow | undefined, autoCompact: AutoCompactInfo | undefined): string {
  const modelContextWindow = modelWindow?.tokens
  const total = contextSize(usage)
  const pct = computePercentage(usage, modelContextWindow, autoCompact)
  const agentWindow = modelWindow?.estimated
    ? undefined
    : modelContextWindow
  const windowIsStated = statedContextWindow(usage, agentWindow, autoCompact) !== undefined
  if (usage.usagePercent !== undefined && (total <= 0 || !windowIsStated)) {
    // The provider states the fill, but no token count or no window. The default window and the one of the model catalog
    // can contradict the stated percentage, so the row omits the window.
    const share = `${Math.round(pct ?? 0)}% of the context window`
    return total > 0
      ? `${formatTokenCount(total)} tokens (${share})`
      : share
  }
  const counts = `${formatTokenCount(total)} / ${formatTokenCount(resolveContextWindow(usage, modelContextWindow, autoCompact))}`
  if (pct === null)
    return counts
  // The percentage is then a share of the threshold and not of the window beside it, so the row states both.
  const compaction = autoCompact?.threshold
    ? `, compacts at ${formatTokenCount(autoCompact.threshold)}`
    : ''
  return `${counts} (${Math.round(pct)}%${compaction})`
}

export function useAgentInfoCard(props: AgentInfoCardProps) {
  /**
   * ONE snapshot per prop, read through a memo.
   *
   * `agent` and `agentSessionInfo` are re-resolved on every read upstream
   * (`getInfo(focusedAgentId())`, `agentTabToInfo(getAgentTab(id))` -- the
   * latter allocates a fresh object each call), so two reads inside one render
   * could answer with two DIFFERENT agents. That is how the Context row came to
   * dereference undefined: its <Show> guard saw one agent's info and its body
   * the next one's.
   *
   * A memo read is guaranteed to return the same value for the whole pass, so
   * every guard and every body below reads `agent()` / `sessionInfo()` and
   * never `props.*`. That makes the card total by construction rather than by a
   * discipline each new row has to remember.
   */
  const agent = createMemo(() => props.agent)
  const sessionInfo = createMemo(() => props.agentSessionInfo)
  const statusDetails = createMemo(() => {
    const details = props.tabDetails
    return details?.badge ? details : undefined
  })
  const gitView = createMemo(() => props.gitView)
  const branchLabel = createMemo(() => props.branchName)
  const homeDir = createMemo(() => props.homeDir)
  const workerName = createMemo(() => props.workerName)
  // One spelling of the kind for the whole card, read by the row's label and by
  // its glyph. A branch stamped onto a tab before its first status push has no
  // git view at all; "Branch" is the safe reading there, because it claims
  // nothing about a directory that a delete would remove.
  const isWorktree = () => gitView()?.isWorktree ?? false

  const hasContextInfo = () => {
    const info = sessionInfo()
    return info?.totalCostUsd != null
      || !!info?.contextUsage
      || Object.keys(info?.rateLimits ?? {}).length > 0
  }

  const sessionDisplaySource = () => agent()?.resumeHandle || agent()?.agentSessionId

  const showInfoTrigger = () => !!statusDetails() || !!sessionDisplaySource() || hasContextInfo()

  const sessionIdDisplay = createMemo(() => {
    const sessionId = sessionDisplaySource()
    return sessionId
      ? formatAgentSessionIdForDisplay(agent()?.agentProvider, sessionId)
      : undefined
  })
  const sessionIdCopyTitle = () => pluginFor(agent()?.agentProvider)?.session?.sessionIdIsFilePath
    ? 'Copy Session File Path'
    : 'Copy Session ID'

  // 1-minute timer for countdown refresh
  const [now, setNow] = createSignal(Date.now())
  const timer = setInterval(() => setNow(Date.now()), 60_000)
  onCleanup(() => clearInterval(timer))

  // The rate-limit rows as a plain array. Derived once so the guard and the
  // <For> read the SAME list instead of each re-resolving `rateLimits` off a
  // prop that answers differently per read.
  const rateLimitList = createMemo(() => Object.values(sessionInfo()?.rateLimits ?? {}))

  // The provider WRAPPED IN AN OBJECT, so a keyed <Show> can carry it.
  //
  // AgentProvider is a numeric enum whose zero value (UNSPECIFIED) is a real
  // answer that agentProviderLabel renders as "Unknown", and `<Show when={0}>`
  // is falsy -- so passing the raw value would hide the row for it. Wrapping
  // makes the guard total: present is always truthy, absent is undefined. The
  // prop is read ONCE here rather than in both the guard and the body, which is
  // the property the whole card is built on.
  const agentProviderRow = createMemo(() => {
    const provider = agent()?.agentProvider
    return provider == null
      ? undefined
      : { provider }
  })

  // Derive urgent rate limit (re-evaluates each minute due to `now()` dependency)
  const urgentRateLimit = createMemo(() => {
    void now() // subscribe to timer ticks
    const rateLimits = sessionInfo()?.rateLimits
    if (!rateLimits)
      return null
    return pickUrgentRateLimit(rateLimits)
  })

  const statusInfo = createMemo(() => {
    const git = gitView()
    const stats = git?.diffStats
    const hasStats = hasDiffStats(stats)
    const badges: string[] = []
    if (!hasStats && git) {
      // Preserve dirty-tree visibility before GetGitFileStatus arrives or when
      // uncommitted edits carry zero line-diff counts (binary edits, pure
      // renames, empty files, or mode/type changes).
      if (git.modified)
        badges.push('Modified')
      if (git.added)
        badges.push('Added')
      if (git.deleted)
        badges.push('Deleted')
      if (git.renamed)
        badges.push('Renamed')
      if (git.typeChanged)
        badges.push('Type-changed')
      if (git.untracked)
        badges.push('Untracked')
    }
    if (git?.conflicted)
      badges.push('Conflicted')
    if (git?.stashed)
      badges.push('Stashed')
    return {
      stats: hasStats
        ? stats
        : undefined,
      badgesText: badges.join(', '),
    }
  })
  const hasStatusRow = createMemo(() => statusInfo().stats !== undefined || statusInfo().badgesText.length > 0)

  const infoHoverCardContent = () => (
    <>
      {/* Every row reads `agent()` / `sessionInfo()`, never `props.*`. The two
          memos are what make a re-read safe: a memo answers with the same value
          for the whole pass, so a guard and its body cannot see two different
          agents. The keyed callbacks below are the second layer -- they hand the
          body the exact value the guard admitted, which keeps a row total even
          if someone later reaches past the memo. */}
      <Show when={statusDetails()}>
        {details => (
          <div class={styles.infoRow} data-testid="info-row-tab-status">
            <span class={styles.infoLabel}>Status</span>
            <TabStatusBadge details={details()} layout="info" disableTooltip />
          </div>
        )}
      </Show>
      <Show when={agentProviderRow()} keyed>
        {row => (
          <div class={styles.infoRow} data-testid="info-row-agent-type">
            <span class={styles.infoLabel}>Agent</span>
            <span class={`${styles.infoValueText} ${styles.infoValueWithIcon}`}>
              <AgentProviderIcon provider={row.provider} size={12} />
              {agentProviderLabel(row.provider)}
            </span>
          </div>
        )}
      </Show>
      <Show when={(agent()?.attemptNumber ?? 0) > 1}>
        <div class={styles.infoRow} data-testid="info-row-attempt">
          <span class={styles.infoLabel}>Attempt</span>
          <span class={styles.infoValueText}>
            {agent()?.attemptNumber}
            <Show when={agent()?.replacesAgentId && props.onPreviousAttempt}>
              {' · '}
              <button class={styles.infoAttemptLink} type="button" onClick={() => props.onPreviousAttempt?.(agent()!.replacesAgentId)} data-testid="previous-agent-attempt">
                Previous Attempt
              </button>
            </Show>
          </span>
        </div>
      </Show>
      <Show when={workerName()} keyed>
        {workerName => (
          <div class={styles.infoRow} data-testid="info-row-worker">
            <span class={styles.infoLabel}>Worker</span>
            <span class={`${styles.infoValueText} ${styles.infoValueWithIcon}`}>
              <Show when={agent()?.workerId}>
                {id => <WorkerIcon workerId={id()} size="xs" />}
              </Show>
              {workerName}
            </span>
          </div>
        )}
      </Show>
      <Show when={sessionDisplaySource()}>
        <div class={styles.infoRow}>
          <span class={styles.infoLabel}>Session ID</span>
          <span class={styles.infoValue} data-testid="session-id-value">{sessionIdDisplay()}</span>
          <CopyButton
            getText={sessionDisplaySource}
            title={sessionIdCopyTitle()}
            testId="session-id-copy"
          />
        </div>
      </Show>
      <Show when={branchLabel()} keyed>
        {name => (
          <div class={styles.infoRow} data-testid="info-row-working-tree">
            {/* Named for what it IS: a linked worktree deletes as a directory,
                a main-repo branch does not, and this card is where a user
                checks which one the agent runs in. The icon repeats the label
                because it is the same glyph the sidebar row and the composer
                chip carry -- this is where a reader connects the three.

                The label states the VALUE too ("Worktree branch"), because
                this card carries no Directory row for the checkout: the
                `Working dir` row below is the AGENT's own directory, which
                sits under the checkout root and often differs from it. Without
                that word the row reads as though the branch name were the
                worktree's directory, with nothing on the card to correct it. */}
            <span class={styles.infoLabel}>{workingTreeBranchRowLabel(isWorktree())}</span>
            {/* The glyph belongs to the VALUE, beside the name it describes,
                the same way the Agent row above carries its provider glyph.
                `infoValueWithIcon` supplies the centring and the tighter gap;
                as a direct child of the row it would take the row's own wider
                gap and read as a third item. */}
            <span class={`${styles.infoValue} ${styles.infoValueWithIcon}`}>
              <WorkingTreeIcon isWorktree={isWorktree()} size="xs" />
              <PathTail path={name} class={styles.infoPathValue} tooltip />
              <Show
                when={(() => {
                  const git = gitView()
                  const parts: string[] = []
                  if (git?.ahead)
                    parts.push(`+${git.ahead}`)
                  if (git?.behind)
                    parts.push(`-${git.behind}`)
                  return parts.length > 0
                    ? `[${parts.join(' ')}]`
                    : ''
                })()}
              >
                {aheadBehind => <span class={styles.infoAheadBehind}>{aheadBehind()}</span>}
              </Show>
            </span>
            <CopyButton
              getText={() => name}
              title="Copy Branch Name"
            />
          </div>
        )}
      </Show>
      <Show when={hasStatusRow()}>
        <div class={styles.infoRow} data-testid="info-row-status">
          <span class={styles.infoLabel}>Git status</span>
          <span class={`${styles.infoValueText} ${styles.infoValueWithIcon}`}>
            <Show when={statusInfo().stats}>
              {s => <DiffStatsBadge stats={s()} />}
            </Show>
            <Show when={statusInfo().badgesText}>
              {text => <span>{text()}</span>}
            </Show>
          </span>
        </div>
      </Show>
      <Show when={agent()?.workingDir} keyed>
        {workingDir => (
          <div class={styles.infoRow} data-testid="info-row-directory">
            {/* The AGENT's own working directory, which is not the working-tree
                root: an agent opened in a subdirectory runs below it. The
                `Directory` row that `WorkingTreeRows` prints IS that root, and
                the `[+]` menu shows both one click apart -- so the two words
                must differ. */}
            <span class={styles.infoLabel}>Working dir</span>
            <PathTail
              path={tildify(workingDir, homeDir())}
              class={styles.infoPathValue}
              mutedPrefix
              strongName
              tooltip={workingDir}
            />
            <CopyButton
              getText={() => workingDir}
              title="Copy Directory Path"
            />
          </div>
        )}
      </Show>
      <Show when={sessionInfo()?.planFilePath} keyed>
        {planFilePath => (
          <div class={styles.infoRow} data-testid="info-row-plan-file">
            <span class={styles.infoLabel}>Plan file</span>
            <PathTail
              path={tildify(planFilePath, homeDir())}
              class={styles.infoPathValue}
              mutedPrefix
              strongName
              tooltip={planFilePath}
            />
            <CopyButton
              getText={() => planFilePath}
              title="Copy Plan File Path"
            />
          </div>
        )}
      </Show>
      <Show when={agent()}>
        {present => <AgentMemoryRows agent={present()} />}
      </Show>
      {/* The row this card was rewritten for. `keyed` + a callback body, not a
          bare `<Show>` around a re-read: the body dereferenced
          `undefined.contextWindow` when a focus switch answered the guard with
          one agent's info and the body with the next agent's. The memo now
          rules that out for the whole pass, and the keyed callback keeps the
          body reading a value it was handed rather than one it looked up. */}
      <Show when={sessionInfo()?.contextUsage} keyed>
        {(usage) => {
          // The compaction threshold arrives after the reading that it applies to. The keyed body runs once for each
          // reading, so the row reads the threshold and the model where Solid tracks them.
          const contextText = () => {
            const currentModel = optionGroup(agent()?.optionGroups, OPTION_ID_MODEL)?.currentValue || ''
            return contextRowText(usage, selectedModelContextWindow(agent()?.optionGroups, currentModel), sessionInfo()?.autoCompact)
          }
          return (
            <div class={styles.infoRow}>
              <span class={styles.infoLabel}>Context</span>
              <span class={styles.infoValueText}>{contextText()}</span>
            </div>
          )
        }}
      </Show>
      {/* Not keyed: a real cost of 0 is falsy, and Show would hide the row.
          The guard stays a null test and the body is total instead. */}
      <Show when={sessionInfo()?.totalCostUsd != null}>
        <div class={styles.infoRow} data-testid="info-row-cost">
          <span class={styles.infoLabel}>Cost</span>
          <span class={styles.infoValueText}>
            $
            {(sessionInfo()?.totalCostUsd ?? 0).toFixed(4)}
          </span>
        </div>
      </Show>
      {/* A plain boolean guard, NOT `keyed` on the list. rateLimitList is a
          memo that allocates a fresh array each run, so keying on it would
          rebuild the whole <For> subtree on every session-info tick -- the
          reconciliation For exists for could never reuse a row. The memo
          already gives both the guard and the <For> the same list, which is
          what the keyed form was reaching for. */}
      <Show when={rateLimitList().length > 0}>
        <For each={rateLimitList()}>
          {(info) => {
            // `rateLimitPopoverLabel` reads the table with `Object.hasOwn`, so a wire
            // value that spells an `Object.prototype` member falls through to the generic
            // heading instead of rendering that function's source.
            const typeLabel = info.label?.trim() || (rateLimitPopoverLabel(info.rateLimitType)
              ?? (info.rateLimitType
                ? `Rate limit (${info.rateLimitType})`
                : 'Rate limit'))

            const resetsAt = getResetsAt(info)
            const statusParts = rateLimitSummaryParts(info)

            const countdown = createMemo(() => {
              void now()
              return typeof resetsAt === 'number'
                ? formatCountdown(resetsAt)
                : null
            })

            return (
              <div class={styles.infoRow}>
                <span class={styles.infoLabel}>{typeLabel}</span>
                <span class={styles.infoValueText}>
                  {statusParts.length > 0
                    ? statusParts.join(', ')
                    : 'Unknown'}
                  <Show when={countdown()}>
                    {', '}
                    <Tooltip {...(typeof resetsAt === 'number'
                      ? {
                          text: formatResetTimestamp(resetsAt),
                        }
                      : {})}
                    >
                      <span>{`resets in ${countdown()}`}</span>
                    </Tooltip>
                  </Show>
                </span>
              </div>
            )
          }}
        </For>
      </Show>
    </>
  )

  return {
    infoHoverCardContent,
    showInfoTrigger,
    urgentRateLimit,
  }
}
