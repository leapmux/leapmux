import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ReviewCommentAnchorSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  fileAnchorGroupScope,
  isAnchorOfVersion,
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
  describe('isAnchorOfVersion', () => {
    const diff = (diffBase: string) => create(ReviewCommentAnchorSchema, { target: { case: 'fileDiff', value: { diffBase } } })
    const lines = (diffBase: string) => create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: { diffBase } } })
    const quote = create(ReviewCommentAnchorSchema, { target: { case: 'fileQuote', value: { quoteExact: 'text' } } })

    it.each([
      ['a diff in the same diff', diff('head-vs-staged'), 'head-vs-staged', true],
      ['a diff in another diff', diff('head-vs-working'), 'merge-base-vs-working', false],
      ['a diff beside the working file', diff('head-vs-working'), 'working', false],
      ['a comment of the command line in the diff of the branch', diff(''), 'merge-base-vs-working', true],
      ['a comment of the command line in another diff', diff(''), 'head-vs-working', false],
      ['lines of the same version', lines('head'), 'head', true],
      ['lines without a version in the working file', lines(''), 'working', true],
      ['lines of the older name of the base', lines('base'), 'merge-base', true],
      ['lines of another version', lines('head'), 'working', false],
      ['lines in a diff', lines('working'), 'head-vs-working', false],
      ['a quote in each version', quote, 'head', true],
    ])('decides for %s', (_name, anchor, version, expected) => {
      expect(isAnchorOfVersion(anchor, version)).toBe(expected)
    })
  })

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
