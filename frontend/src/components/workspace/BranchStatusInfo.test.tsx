import type { AffectedTabs, BranchSnapshot } from './BranchStatusInfo'
import type { BranchGitFixture } from '~/test-support/gitBranchFixtures'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCommitComparisonBasis, GitCommitComparisonFailure, GitCommitComparisonSchema, GitPublicationSchema, GitPublicationState } from '~/generated/proto/leapmux/v1/git_pb'
import { makeCommitLoss, splitBranchGitFixture } from '~/test-support/gitBranchFixtures'
import { BranchStatusInfo, countAffectedTabs, hasPushableWork } from './BranchStatusInfo'

function gitState(overrides: BranchGitFixture = {}) {
  return splitBranchGitFixture({ canPush: true, ...overrides }).gitState
}

function branch(overrides: Partial<BranchSnapshot> = {}): BranchSnapshot {
  return {
    isWorktree: false,
    branchName: 'feature',
    directory: '/Users/dev/repos/leapmux',
    homeDir: '/Users/dev',
    gitState: gitState(),
    ...overrides,
  }
}

function affectedTabs(counts: AffectedTabs['counts'] = {}, willStop = true): AffectedTabs {
  return { counts, willStop }
}

describe('BranchStatusInfo', () => {
  it('names the main working tree a branch and gives its directory', () => {
    render(() => <BranchStatusInfo branch={branch()} affectedTabs={affectedTabs()} />)

    expect(screen.getByText('Branch')).toBeInTheDocument()
    expect(screen.queryByText('Worktree branch')).toBeNull()
    // The directory shows for a plain branch too. Without it a user with two
    // clones of the same repo cannot tell which one the dialog acts on.
    expect(screen.getByTestId('working-tree-directory').textContent).toBe('~/repos/leapmux')
  })

  it('names a linked worktree and gives its directory', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({ isWorktree: true, directory: '/Users/dev/repos/leapmux-worktrees/wt' })}
        affectedTabs={affectedTabs()}
      />
    ))

    // "Worktree branch", not "Worktree": the value beside it is the branch
    // name, and a bare kind read as though it were the directory.
    expect(screen.getByText('Worktree branch')).toBeInTheDocument()
    expect(screen.queryByText('Branch')).toBeNull()
    expect(screen.getByTestId('working-tree-directory').textContent)
      .toBe('~/repos/leapmux-worktrees/wt')
  })

  // The path used to render raw here while every other surface tilde-compressed
  // it, so the same directory read two ways in two places.
  it('leaves the directory absolute when the worker home dir is unknown', () => {
    // An unknown home dir is the ABSENT field on a snapshot -- omitted, not
    // written undefined -- which is how the row's worker lookup answers it.
    const unknownHomeDir = branch()
    delete unknownHomeDir.homeDir
    render(() => (
      <BranchStatusInfo
        branch={unknownHomeDir}
        affectedTabs={affectedTabs()}
      />
    ))

    expect(screen.getByTestId('working-tree-directory').textContent)
      .toBe('/Users/dev/repos/leapmux')
  })

  it('shows clean message when nothing to lose', () => {
    render(() => <BranchStatusInfo branch={branch()} affectedTabs={affectedTabs()} />)
    expect(screen.getByText(/No uncommitted changes or commits ahead of the upstream/)).toBeInTheDocument()
  })

  it('shows unpushed commit count', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ unpushedCommitCount: 3 }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.getByText(/3 commits/)).toBeInTheDocument()
    expect(screen.getByText(/not pushed/)).toBeInTheDocument()
  })

  // The warning beside this block states how many commits the deletion loses. A
  // second count, of the commits that are not pushed, reads as another loss.
  it.each([
    {
      basis: 'the upstream',
      state: gitState({ unpushedCommitCount: 3 }),
      count: /not pushed/,
    },
    {
      basis: 'the fetched origin branches',
      state: gitState({ remoteBranchMissing: true, unpushedCommitCount: 3 }),
      count: /absent from fetched origin branches/,
    },
    {
      basis: 'nothing, without an origin',
      state: gitState({
        comparison: create(GitCommitComparisonSchema, {
          basis: GitCommitComparisonBasis.FETCHED_ORIGIN,
          result: { case: 'unavailable', value: GitCommitComparisonFailure.NO_ORIGIN },
        }),
      }),
      count: /Commit comparison is unavailable/,
    },
  ])('leaves out the comparison with $basis when a warning counts the lost commits', ({ state, count }) => {
    render(() => <BranchStatusInfo branch={branch({ gitState: state })} commitLoss={makeCommitLoss(2)} />)
    expect(screen.queryByText(count)).toBeNull()
    // The push destination stays, because it explains the Push button.
    expect(screen.getByText(/push destination|Push targets/)).toBeInTheDocument()
  })

  it('keeps the commit count beside a loss that the Worker could not count', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ unpushedCommitCount: 3 }),
        })}
        commitLoss={makeCommitLoss(0)}
      />
    ))
    expect(screen.getByText(/3 commits/)).toHaveTextContent('3 commits not pushed.')
  })

  it('shows the missing upstream and the verified commit result separately', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ remoteBranchMissing: true }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.getByText('Upstream branch is missing locally.')).toBeInTheDocument()
    expect(screen.getByText('All commits are reachable from fetched origin branches.')).toBeInTheDocument()
    expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
  })

  it('reports commits absent from fetched origin branches when the upstream is missing', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ remoteBranchMissing: true, unpushedCommitCount: 1 }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.getByText('Upstream branch is missing locally.')).toBeInTheDocument()
    expect(screen.getByText('1 commit absent from fetched origin branches.')).toBeInTheDocument()
  })

  it('reports an unavailable count when the upstream is missing and there are no fetched origin refs', () => {
    const state = gitState({
      remoteBranchMissing: true,
      comparison: create(GitCommitComparisonSchema, {
        basis: GitCommitComparisonBasis.FETCHED_ORIGIN,
        result: { case: 'unavailable', value: GitCommitComparisonFailure.NO_FETCHED_ORIGIN_REFS },
      }),
    })
    render(() => <BranchStatusInfo branch={branch({ gitState: state })} affectedTabs={affectedTabs()} />)

    expect(screen.getByText('Upstream branch is missing locally.')).toBeInTheDocument()
    expect(screen.getByText('Commit comparison is unavailable because no origin branches are fetched.')).toBeInTheDocument()
    expect(screen.queryByText('All commits are reachable from fetched origin branches.')).toBeNull()
    expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
  })

  it('reports an unconfigured upstream when the branch can be pushed', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ upstreamExists: false, canPush: true }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.getByText('Branch has no configured upstream.')).toBeInTheDocument()
  })

  it('reports an unavailable commit comparison with no origin or upstream', () => {
    const state = gitState({
      originExists: false,
      upstreamExists: false,
      canPush: false,
      comparison: create(GitCommitComparisonSchema, {
        basis: GitCommitComparisonBasis.FETCHED_ORIGIN,
        result: { case: 'unavailable', value: GitCommitComparisonFailure.NO_ORIGIN },
      }),
    })
    render(() => <BranchStatusInfo branch={branch({ gitState: state })} affectedTabs={affectedTabs()} />)

    expect(screen.getByText('Commit comparison is unavailable because origin is not configured.')).toBeInTheDocument()
    expect(screen.queryByText('No uncommitted changes or commits ahead of the upstream.')).toBeNull()
  })

  it('uses fetched origin wording for a count without a configured upstream', () => {
    const state = gitState({ upstreamExists: false, unpushedCommitCount: 2 })
    render(() => <BranchStatusInfo branch={branch({ gitState: state })} affectedTabs={affectedTabs()} />)

    expect(screen.getByText('2 commits absent from fetched origin branches.')).toBeInTheDocument()
  })

  it('omits the unconfigured upstream line when the branch cannot be pushed', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ upstreamExists: false, canPush: false }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.queryByText('Branch has no configured upstream.')).toBeNull()
  })

  it('renders the diff badge when there are uncommitted changes', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({
            hasUncommittedChanges: true,
            diffAdded: 4,
            diffDeleted: 2,
            diffUntracked: 1,
          }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.getByText(/Uncommitted changes:/)).toBeInTheDocument()
  })

  it('hides the clean message once there are unpushed commits', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch({
          gitState: gitState({ unpushedCommitCount: 1 }),
        })}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.queryByText(/No uncommitted changes or commits ahead of the upstream/)).toBeNull()
  })

  it('formats affected tabs with both kinds present', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.AGENT]: 2, [TabType.TERMINAL]: 1 })}
      />
    ))
    expect(screen.getByText('2 agents and 1 terminal will be stopped.')).toBeInTheDocument()
  })

  it('omits a side when its count is zero', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.AGENT]: 0, [TabType.TERMINAL]: 1 })}
      />
    ))
    expect(screen.getByText('1 terminal will be stopped.')).toBeInTheDocument()
  })

  it('uses "will keep running" copy when affectedTabs.willStop is false', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.AGENT]: 1, [TabType.TERMINAL]: 0 }, false)}
      />
    ))
    expect(screen.getByText('1 agent will keep running.')).toBeInTheDocument()
  })

  it('hides the affected-tabs line when all counts are zero', () => {
    render(() => <BranchStatusInfo branch={branch()} affectedTabs={affectedTabs()} />)
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
    expect(screen.queryByText(/will be closed/)).toBeNull()
  })

  it('renders the FILE-only affected-tabs line without a "will be stopped" verb', () => {
    // FILE tabs hold no running process, so the dialog must say
    // "<n file(s)> will be closed" instead of misleadingly stamping
    // them with the stopped/running verb meant for agents/terminals.
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.FILE]: 2 }, true)}
      />
    ))
    expect(screen.getByText('2 files will be closed.')).toBeInTheDocument()
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
  })

  it('appends FILE count to the process line when agents/terminals are also affected', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.AGENT]: 1, [TabType.FILE]: 3 }, true)}
      />
    ))
    expect(screen.getByText('1 agent will be stopped, 3 files will be closed.')).toBeInTheDocument()
  })

  // A Browser tab holds no process of the branch either, so it joins the files
  // and the images after the verb, never the agents before it.
  it('counts one browser tab as a closed viewer, not as a stopped process', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({ [TabType.BROWSER]: 1 }, false)}
      />
    ))
    expect(screen.getByText('1 browser will be closed.')).toBeInTheDocument()
    expect(screen.queryByText(/will be stopped/)).toBeNull()
    expect(screen.queryByText(/will keep running/)).toBeNull()
  })

  it('pluralizes browser tabs and lists three viewer kinds with commas', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({
          [TabType.AGENT]: 1,
          [TabType.TERMINAL]: 2,
          [TabType.FILE]: 1,
          [TabType.IMAGE]: 1,
          [TabType.BROWSER]: 2,
        })}
      />
    ))
    expect(screen.getByText('1 agent and 2 terminals will be stopped, 1 file, 1 image and 2 browsers will be closed.')).toBeInTheDocument()
  })

  it('counts artifact and artifact group tabs as closed viewers', () => {
    render(() => (
      <BranchStatusInfo
        branch={branch()}
        affectedTabs={affectedTabs({
          [TabType.ARTIFACT]: 1,
          [TabType.ARTIFACT_GROUP]: 2,
        })}
      />
    ))
    expect(screen.getByText('1 artifact and 2 artifact groups will be closed.')).toBeInTheDocument()
    expect(screen.queryByText(/will be stopped/)).toBeNull()
  })

  it('hides the clean message when gitState is undefined (fast-path skipped)', () => {
    // The fast path that skips the snapshot leaves the field ABSENT rather
    // than writing undefined -- the component's Show reads either the same.
    const skippedGitState = branch()
    delete skippedGitState.gitState
    render(() => (
      <BranchStatusInfo
        branch={skippedGitState}
        affectedTabs={affectedTabs()}
      />
    ))
    expect(screen.queryByText(/No uncommitted changes or commits ahead of the upstream/)).toBeNull()
    expect(screen.queryByText(/Uncommitted changes:/)).toBeNull()
  })
})

describe('hasPushableWork', () => {
  it('returns false for an undefined gitState', () => {
    expect(hasPushableWork(undefined)).toBe(false)
  })

  it('returns false when canPush is false, regardless of pending work', () => {
    // Capability check fails first — no point offering the button.
    expect(hasPushableWork(gitState({ canPush: false, hasUncommittedChanges: true }))).toBe(false)
    expect(hasPushableWork(gitState({ canPush: false, unpushedCommitCount: 3 }))).toBe(false)
    expect(hasPushableWork(gitState({ canPush: false, remoteBranchMissing: true }))).toBe(false)
    expect(hasPushableWork(gitState({ canPush: false, upstreamExists: false }))).toBe(false)
  })

  it('returns false for a clean tree against an existing upstream', () => {
    // Mirrors the "No uncommitted changes or commits ahead of the upstream." condition
    // in BranchStatusInfo — when that line shows, the button is a no-op.
    expect(hasPushableWork(gitState())).toBe(false)
  })

  it('offers Push when the publication destination is missing even if the upstream is current', () => {
    const publication = create(GitPublicationSchema, {
      destinationRef: 'refs/heads/published',
      state: GitPublicationState.NOT_FETCHED,
    })
    expect(hasPushableWork(gitState({ publication }))).toBe(true)
  })

  it('hides Push when the publication destination is current even if the upstream is behind', () => {
    const publication = create(GitPublicationSchema, {
      destinationRef: 'refs/heads/published',
      state: GitPublicationState.UP_TO_DATE,
    })
    expect(hasPushableWork(gitState({ publication, unpushedCommitCount: 2 }))).toBe(false)
  })

  it('returns true when there are uncommitted changes', () => {
    expect(hasPushableWork(gitState({ hasUncommittedChanges: true }))).toBe(true)
  })

  it('returns true when there are unpushed commits', () => {
    expect(hasPushableWork(gitState({ unpushedCommitCount: 1 }))).toBe(true)
  })

  it('returns true when the remote branch is missing', () => {
    expect(hasPushableWork(gitState({ remoteBranchMissing: true }))).toBe(true)
  })

  it('returns true when no upstream is set yet (first push)', () => {
    expect(hasPushableWork(gitState({ upstreamExists: false }))).toBe(true)
  })
})

describe('countAffectedTabs', () => {
  it('returns an empty record for no tabs', () => {
    expect(countAffectedTabs([])).toEqual({})
  })

  it('tallies each tab kind by TabType', () => {
    expect(countAffectedTabs([
      { id: 'a1', workspaceId: 'ws', type: TabType.AGENT },
      { id: 'a2', workspaceId: 'ws', type: TabType.AGENT },
      { id: 't1', workspaceId: 'ws', type: TabType.TERMINAL },
      { id: 'f1', workspaceId: 'ws', type: TabType.FILE },
      { id: 'i1', workspaceId: 'ws', type: TabType.IMAGE },
      { id: 'b1', workspaceId: 'ws', type: TabType.BROWSER },
      { id: 'b2', workspaceId: 'ws', type: TabType.BROWSER },
    ])).toEqual({
      [TabType.AGENT]: 2,
      [TabType.TERMINAL]: 1,
      [TabType.FILE]: 1,
      [TabType.IMAGE]: 1,
      [TabType.BROWSER]: 2,
    })
  })
})
