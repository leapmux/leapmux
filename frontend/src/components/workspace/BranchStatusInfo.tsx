import type { Component } from 'solid-js'
import type { BranchGitState, CommitLoss, GitPublication } from '~/generated/proto/leapmux/v1/git_pb'
import type { PathFlavor } from '~/lib/paths'
import type { Tab } from '~/stores/tab.types'
import { Show } from 'solid-js'
import { WorkingTreeRows } from '~/components/common/WorkingTree'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCommitComparisonBasis, GitCommitComparisonFailure, GitPublicationState } from '~/generated/proto/leapmux/v1/git_pb'
import { pluralize } from '~/lib/plural'
import { diffStatsFromRepo } from '~/stores/repoGit.store'
import * as css from './BranchStatusInfo.css'

export interface BranchSnapshot {
  /** Worktree disposition — true when the branch is a linked worktree. */
  isWorktree: boolean
  branchName: string
  /**
   * The working-tree root this snapshot describes: the worktree directory
   * when `isWorktree`, the main repo root otherwise.
   *
   * It is stated for BOTH kinds. A dialog that named the directory only for a
   * worktree left the reader of a branch dialog with no way to tell which of
   * two clones it was about to act on.
   */
  directory: string
  /** The worker's home directory, for the tilde compression. */
  homeDir?: string
  /** The worker's path flavor. Absent lets `tildify` sniff it from the path. */
  flavor?: PathFlavor
  /**
   * Shared diff/push snapshot. Undefined when the caller's RPC took a
   * fast path that skipped the snapshot — the component renders the
   * branch label without any uncommitted/unpushed lines in that case.
   */
  gitState?: BranchGitState
}

export type AffectedTabCounts = Partial<Record<TabType, number>>

export interface AffectedTabs {
  /**
   * Per-kind tab counts keyed by `TabType`. Process kinds (`AGENT`, `TERMINAL`)
   * take the `willStop` verb; viewer kinds (`FILE`, `IMAGE`, `BROWSER`) hold no
   * branch process and are always described as "will be closed".
   */
  counts: AffectedTabCounts
  /** True when these tabs will be stopped; false when they keep running. */
  willStop: boolean
}

const PROCESS_TAB_LABELS: ReadonlyArray<readonly [TabType, string]> = [
  [TabType.AGENT, 'agent'],
  [TabType.TERMINAL, 'terminal'],
]

const VIEWER_TAB_LABELS: ReadonlyArray<readonly [TabType, string]> = [
  [TabType.FILE, 'file'],
  [TabType.IMAGE, 'image'],
  [TabType.ARTIFACT, 'artifact'],
  [TabType.ARTIFACT_GROUP, 'artifact group'],
  [TabType.BROWSER, 'browser'],
  [TabType.COMPUTER, 'computer'],
]

/** Tally tabs by `TabType` for `BranchStatusInfo`'s `affectedTabs`. */
export function countAffectedTabs(tabs: readonly Tab[]): AffectedTabCounts {
  const counts: AffectedTabCounts = {}
  for (const tab of tabs)
    counts[tab.type] = (counts[tab.type] ?? 0) + 1
  return counts
}

function hasAnyAffectedTabs(t: AffectedTabs | undefined): boolean {
  if (!t)
    return false
  for (const [type] of PROCESS_TAB_LABELS) {
    if ((t.counts[type] ?? 0) > 0)
      return true
  }
  for (const [type] of VIEWER_TAB_LABELS) {
    if ((t.counts[type] ?? 0) > 0)
      return true
  }
  return false
}

export interface BranchGitStatusLinesProps {
  gitState: BranchGitState
  /** Suppress the clean summary when working-tree contents were not fully inspected. */
  uninspectedWorkingTree?: boolean | undefined
  /**
   * The lost commits that a warning beside these lines states. Its count
   * replaces the comparison with the remote, because two counts of commits
   * read as two losses. A loss without a count (0) keeps the comparison.
   */
  commitLoss?: CommitLoss | undefined
}

export interface BranchStatusInfoProps {
  branch: BranchSnapshot
  affectedTabs?: AffectedTabs | undefined
  /** See {@link BranchGitStatusLinesProps.uninspectedWorkingTree}. */
  uninspectedWorkingTree?: boolean | undefined
  /** See {@link BranchGitStatusLinesProps.commitLoss}. */
  commitLoss?: CommitLoss | undefined
}

// A clean checkout has a verified zero count against its upstream, no
// uncommitted changes, and no uninspected working-tree contents.
function isClean(gs: BranchGitState, uninspectedWorkingTree = false): boolean {
  return !uninspectedWorkingTree
    && !gs.hasUncommittedChanges
    && gs.comparison?.basis === GitCommitComparisonBasis.UPSTREAM
    && gs.comparison.result.case === 'aheadCount'
    && gs.comparison.result.value === 0
}

// Hide Push for a clean tree only when the fetched destination matches it.
// An unavailable publication check can still leave work for Git to publish.
export function hasPushableWork(gs: BranchGitState | undefined): boolean {
  return !!gs?.canPush && (gs.hasUncommittedChanges || gs.publication?.state !== GitPublicationState.UP_TO_DATE)
}

function comparisonUnavailableMessage(reason: GitCommitComparisonFailure | undefined): string {
  switch (reason) {
    case GitCommitComparisonFailure.NO_ORIGIN:
      return 'Commit comparison is unavailable because origin is not configured.'
    case GitCommitComparisonFailure.NO_FETCHED_ORIGIN_REFS:
      return 'Commit comparison is unavailable because no origin branches are fetched.'
    case GitCommitComparisonFailure.CONFIGURATION:
      return 'Git configuration could not be read for commit comparison.'
    case GitCommitComparisonFailure.UPSTREAM:
      return 'The upstream branch could not be read for commit comparison.'
    case GitCommitComparisonFailure.FETCHED_ORIGIN_REFS:
      return 'Fetched origin refs could not be read for commit comparison.'
    case GitCommitComparisonFailure.HISTORY:
      return 'Git could not count commits for comparison.'
    default:
      return 'Commit comparison is unavailable.'
  }
}

function publicationStatus(publication: GitPublication): string {
  const ref = publication.destinationRef
  const label = ref.startsWith('refs/heads/')
    ? `origin/${ref.slice('refs/heads/'.length)}`
    : `origin (${ref})`
  switch (publication.state) {
    case GitPublicationState.NOT_FETCHED:
      return `Push targets ${label}. Its tip has not been fetched.`
    case GitPublicationState.UP_TO_DATE:
      return `The fetched push destination ${label} matches the local branch.`
    case GitPublicationState.DIFFERENT:
      return `The fetched push destination ${label} differs from the local branch.`
    default:
      return ref
        ? `Push targets ${label}. Its status is unavailable.`
        : 'Git could not determine the push destination from local configuration.'
  }
}

/**
 * Git diff, commit-comparison, and publication lines for one checkout without
 * the kind/branch/directory header rows.
 */
export const BranchGitStatusLines: Component<BranchGitStatusLinesProps> = (props) => {
  const showsComparison = () => (props.commitLoss?.commitCount ?? 0) === 0
  const comparison = () => props.gitState.comparison
  const usesOriginComparison = () => comparison()?.basis === GitCommitComparisonBasis.FETCHED_ORIGIN
  const count = () => {
    const result = comparison()?.result
    return result?.case === 'aheadCount'
      ? result.value
      : undefined
  }
  const comparisonFailure = () => {
    const result = comparison()?.result
    return result?.case === 'unavailable'
      ? result.value
      : undefined
  }
  return (
    <div class={css.statusLines}>
      <Show when={props.gitState.hasUncommittedChanges}>
        <div>
          Uncommitted changes:
          {' '}
          <DiffStatsBadge stats={diffStatsFromRepo(props.gitState)} />
        </div>
      </Show>
      <Show when={showsComparison() && Math.max(0, count() ?? 0)}>
        {ahead => (
          <div>
            {pluralize(ahead(), 'commit')}
            {' '}
            {usesOriginComparison()
              ? 'absent from fetched origin branches.'
              : 'not pushed.'}
          </div>
        )}
      </Show>
      <Show when={props.gitState.remoteBranchMissing}>
        <div>Upstream branch is missing locally.</div>
      </Show>
      <Show when={showsComparison() && usesOriginComparison() && count() === 0}>
        <div>All commits are reachable from fetched origin branches.</div>
      </Show>
      <Show when={showsComparison() && count() === undefined}>
        <div>{comparisonUnavailableMessage(comparisonFailure())}</div>
      </Show>
      <Show when={!props.gitState.upstreamExists && props.gitState.canPush}>
        <div>Branch has no configured upstream.</div>
      </Show>
      <Show when={isClean(props.gitState, props.uninspectedWorkingTree)}>
        <div>No uncommitted changes or commits ahead of the upstream.</div>
      </Show>
      <Show when={props.gitState.publication}>
        {publication => <div>{publicationStatus(publication())}</div>}
      </Show>
    </div>
  )
}

// Shared status block rendered by both the last-tab-close dialog and the
// Delete branch dialog so they show identical fields and copy. The lines
// are stacked in an inner flex column with a small gap (see
// `BranchStatusInfo.css.ts`) so the consumer's own vstack gap can stay
// at its normal `gap-4` cadence without doubling against Oat's default
// `<p>` margin.
export const BranchStatusInfo: Component<BranchStatusInfoProps> = (props) => {
  return (
    <div class={css.statusLines}>
      {/* The kind and the directory, in the same two labelled rows the sidebar
          row and the composer chip show on hover. One component for all three,
          so a dialog cannot call a worktree a branch while the row that opened
          it does not. */}
      <WorkingTreeRows
        isWorktree={props.branch.isWorktree}
        name={props.branch.branchName}
        directory={props.branch.directory}
        singleLine
        {...(props.branch.homeDir !== undefined
          ? { homeDir: props.branch.homeDir }
          : {})}
        {...(props.branch.flavor !== undefined
          ? { flavor: props.branch.flavor }
          : {})}
      />
      <Show when={props.branch.gitState}>
        {gs => (
          <BranchGitStatusLines
            gitState={gs()}
            uninspectedWorkingTree={props.uninspectedWorkingTree}
            commitLoss={props.commitLoss}
          />
        )}
      </Show>
      <Show when={hasAnyAffectedTabs(props.affectedTabs)
        ? props.affectedTabs
        : undefined}
      >
        {affected => <div>{formatAffectedTabs(affected())}</div>}
      </Show>
    </div>
  )
}

// "<agent(s)> and <terminal(s)> will be stopped." reads naturally when
// at least one process is involved. A viewer-only close has no process
// to stop, so the sentence collapses to "<n file(s)> will be closed."
// to avoid the misleading "will be stopped" verb.
function formatAffectedTabs(t: AffectedTabs): string {
  const processParts: string[] = []
  for (const [type, label] of PROCESS_TAB_LABELS) {
    const count = t.counts[type] ?? 0
    if (count > 0)
      processParts.push(pluralize(count, label))
  }
  const viewerParts: string[] = []
  for (const [type, label] of VIEWER_TAB_LABELS) {
    const count = t.counts[type] ?? 0
    if (count > 0)
      viewerParts.push(pluralize(count, label))
  }
  const closed = joinWithAnd(viewerParts)
  if (processParts.length > 0) {
    const verb = t.willStop ? 'will be stopped' : 'will keep running'
    const head = `${joinWithAnd(processParts)} ${verb}`
    if (closed)
      return `${head}, ${closed} will be closed.`
    return `${head}.`
  }
  return `${closed || pluralize(0, 'file')} will be closed.`
}

/** "a", "a and b", or "a, b and c". */
function joinWithAnd(parts: readonly string[]): string {
  if (parts.length <= 2)
    return parts.join(' and ')
  return `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}`
}
