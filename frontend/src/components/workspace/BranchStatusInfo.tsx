import type { Component } from 'solid-js'
import type { BranchGitState, GitPublication } from '~/generated/proto/leapmux/v1/git_pb'
import type { PathFlavor } from '~/lib/paths'
import { Show } from 'solid-js'
import { WorkingTreeRows } from '~/components/common/WorkingTree'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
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

export interface AffectedTabs {
  agents: number
  terminals: number
  /**
   * File-tab count. FILE tabs hold no running process, so they never
   * contribute to the "will be stopped / keep running" verb — they're
   * listed alongside agents/terminals only when relevant (e.g. the
   * delete-branch dialog enumerating the whole branch group, or the
   * last-tab dialog where the closed tab is itself a FILE tab).
   */
  files: number
  /**
   * Image-tab count, counted separately from `files` rather than folded into
   * it: an IMAGE tab shows an image the agent returned, not a file, and
   * "1 file will be closed" would name something the user never opened.
   */
  images: number
  /**
   * Browser-tab count. A BROWSER tab, like a FILE tab, holds no process of the
   * branch, so it never contributes to the "will be stopped / keep running"
   * verb; its close ends a browser session.
   */
  browsers: number
  /** True when these tabs will be stopped; false when they keep running. */
  willStop: boolean
}

export interface BranchStatusInfoProps {
  branch: BranchSnapshot
  affectedTabs: AffectedTabs
}

// A clean checkout has a verified zero count against its upstream and no
// uncommitted changes.
function isClean(gs: BranchGitState): boolean {
  return !gs.hasUncommittedChanges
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
        {...(props.branch.homeDir !== undefined
          ? { homeDir: props.branch.homeDir }
          : {})}
        {...(props.branch.flavor !== undefined
          ? { flavor: props.branch.flavor }
          : {})}
      />
      <Show when={props.branch.gitState}>
        {(gs) => {
          const comparison = () => gs().comparison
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
            <>
              <Show when={gs().hasUncommittedChanges}>
                <div>
                  Uncommitted changes:
                  {' '}
                  <DiffStatsBadge stats={diffStatsFromRepo(gs())} />
                </div>
              </Show>
              <Show when={Math.max(0, count() ?? 0)}>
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
              <Show when={gs().remoteBranchMissing}>
                <div>Upstream branch is missing locally.</div>
              </Show>
              <Show when={usesOriginComparison() && count() === 0}>
                <div>All commits are reachable from fetched origin branches.</div>
              </Show>
              <Show when={count() === undefined}>
                <div>{comparisonUnavailableMessage(comparisonFailure())}</div>
              </Show>
              <Show when={!gs().upstreamExists && gs().canPush}>
                <div>Branch has no configured upstream.</div>
              </Show>
              <Show when={isClean(gs())}>
                <div>No uncommitted changes or commits ahead of the upstream.</div>
              </Show>
              <Show when={gs().publication}>
                {publication => <div>{publicationStatus(publication())}</div>}
              </Show>
            </>
          )
        }}
      </Show>
      <Show when={props.affectedTabs.agents > 0 || props.affectedTabs.terminals > 0 || props.affectedTabs.files > 0 || props.affectedTabs.images > 0 || props.affectedTabs.browsers > 0}>
        <div>{formatAffectedTabs(props.affectedTabs)}</div>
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
  if (t.agents > 0)
    processParts.push(pluralize(t.agents, 'agent'))
  if (t.terminals > 0)
    processParts.push(pluralize(t.terminals, 'terminal'))
  const viewerParts: string[] = []
  if (t.files > 0)
    viewerParts.push(pluralize(t.files, 'file'))
  if (t.images > 0)
    viewerParts.push(pluralize(t.images, 'image'))
  if (t.browsers > 0)
    viewerParts.push(pluralize(t.browsers, 'browser'))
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
