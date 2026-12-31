import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  fileAnchorGroupScope,
  matchesFileAnchor,
  resolveFileAnchorJump,
  sameResolvedFilePath,
} from './draftCommentFileAnchor'

function makeFileComment(opts: {
  id?: string
  filePath: string
  workingDir?: string
  repoRoot?: string
  branchName?: string
}) {
  return create(ReviewDraftCommentSchema, {
    id: opts.id ?? 'c1',
    repoRoot: opts.repoRoot ?? '',
    branchName: opts.branchName ?? '',
    anchor: {
      target: {
        case: 'fileDiff',
        value: {
          filePath: opts.filePath,
          workingDir: opts.workingDir ?? '',
          side: ReviewCommentSide.NEW,
          newStartLine: 1,
          newEndLine: 1,
        },
      },
    },
    body: 'Note',
  })
}

describe('draftCommentFileAnchor', () => {
  it('compares Windows and uncleaned resolved file paths canonically', () => {
    expect(sameResolvedFilePath('C:\\Repo\\src\\app.ts', 'c:\\repo\\src\\app.ts')).toBe(true)
    expect(sameResolvedFilePath('/repo//src/./app.ts', '/repo/src/app.ts')).toBe(true)
    expect(sameResolvedFilePath('/repo/src/a.ts', '/repo/src/b.ts')).toBe(false)
  })

  it('separates colliding relative paths across repos or branches while merging CLI and UI comments on the same repo+branch', () => {
    const repoA = makeFileComment({ filePath: 'README.md', workingDir: '/repo-a', repoRoot: '/repo-a', branchName: 'main' })
    const repoB = makeFileComment({ filePath: 'README.md', workingDir: '/repo-b', repoRoot: '/repo-b', branchName: 'main' })
    const wt1 = makeFileComment({ filePath: 'README.md', workingDir: '/wt-1', repoRoot: '/shared', branchName: 'feat-1' })
    const cliWt1 = makeFileComment({ filePath: 'README.md', workingDir: '', repoRoot: '/shared', branchName: 'feat-1' })
    const wt2 = makeFileComment({ filePath: 'README.md', workingDir: '/wt-2', repoRoot: '/shared', branchName: 'feat-2' })

    expect(fileAnchorGroupScope('w1', repoA)?.key).not.toBe(fileAnchorGroupScope('w1', repoB)?.key)
    expect(fileAnchorGroupScope('w1', wt1)?.key).toBe(fileAnchorGroupScope('w1', cliWt1)?.key)
    expect(fileAnchorGroupScope('w1', wt1)?.key).not.toBe(fileAnchorGroupScope('w1', wt2)?.key)
    expect(fileAnchorGroupScope('w1', wt2)?.scopeLabel).toBe('shared · feat-2')
  })

  it('resolves jump targets to a matching worktree and refuses opening a checkout on a different branch', () => {
    const cliComment = makeFileComment({ filePath: 'src/app.ts', repoRoot: '/shared', branchName: 'feat-1' })

    // Prefers open worktree on the matching branch.
    expect(resolveFileAnchorJump(cliComment, [
      { dir: '/wt-2', repoRoot: '/shared', branch: 'feat-2' },
      { dir: '/wt-1', repoRoot: '/shared', branch: 'feat-1' },
    ])).toEqual({
      ok: true,
      workingDir: '/wt-1',
      absoluteFilePath: '/wt-1/src/app.ts',
    })

    // Refuses opening a wrong-branch checkout when no matching branch is open.
    const wrongBranch = resolveFileAnchorJump(cliComment, [
      { dir: '/wt-2', repoRoot: '/shared', branch: 'feat-2' },
    ])
    expect(wrongBranch.ok).toBe(false)
    if (!wrongBranch.ok)
      expect(wrongBranch.reason).toContain('feat-1')

    // Recorded workingDir whose open checkout switched to another branch is also refused.
    const switchedUiComment = makeFileComment({
      filePath: 'src/app.ts',
      workingDir: '/wt-1',
      repoRoot: '/shared',
      branchName: 'feat-1',
    })
    const switched = resolveFileAnchorJump(switchedUiComment, [
      { dir: '/wt-1', repoRoot: '/shared', branch: 'main' },
    ])
    expect(switched.ok).toBe(false)

    // Cleans joined paths for Windows checkouts.
    const winComment = makeFileComment({ filePath: 'src/app.ts', workingDir: 'C:\\Repo\\' })
    expect(resolveFileAnchorJump(winComment, [])).toEqual({
      ok: true,
      workingDir: 'C:\\Repo',
      absoluteFilePath: 'C:\\Repo\\src\\app.ts',
    })
  })

  it('enforces branch isolation in matchesFileAnchor', () => {
    const c = makeFileComment({ filePath: 'README.md', workingDir: '/wt-1', repoRoot: '/shared', branchName: 'feat-1' })
    expect(matchesFileAnchor(c, '/wt-2/README.md', {
      checkoutRoot: '/wt-2',
      checkoutRepoRoot: '/shared',
      checkoutBranch: 'feat-2',
    })).toBe(false)
    expect(matchesFileAnchor(c, '/wt-1/README.md', {
      checkoutRoot: '/wt-1',
      checkoutRepoRoot: '/shared',
      checkoutBranch: 'feat-1',
    })).toBe(true)
  })
})
