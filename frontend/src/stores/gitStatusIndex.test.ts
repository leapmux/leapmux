import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { createGitStatusIndex } from './gitStatusIndex'

function entry(path: string, init: MessageInitShape<typeof GitFileStatusEntrySchema> = {}) {
  return create(GitFileStatusEntrySchema, { path, unstagedStatus: GitFileStatusCode.MODIFIED, ...init })
}

function relToRepo(path: string): string | null {
  if (path === '/repo')
    return ''
  return path.startsWith('/repo/')
    ? path.slice('/repo/'.length)
    : null
}

describe('createGitStatusIndex', () => {
  it('adds the changes of each file to every directory above it', () => createRoot((dispose) => {
    const index = createGitStatusIndex(() => [
      entry('src/a.ts', { linesAdded: 3, linesDeleted: 1, stagedLinesAdded: 2 }),
      entry('src/deep/b.ts', { linesAdded: 1 }),
      entry('src/new.ts', { unstagedStatus: GitFileStatusCode.UNTRACKED }),
    ], relToRepo)
    expect(index.getNodeDiffStats('/repo', true)).toEqual({ added: 6, deleted: 1, untracked: 1 })
    expect(index.getNodeDiffStats('/repo/src', true)).toEqual({ added: 6, deleted: 1, untracked: 1 })
    expect(index.getNodeDiffStats('/repo/src/deep', true)).toEqual({ added: 1, deleted: 0, untracked: 0 })
    expect(index.getNodeDiffStats('/repo/docs', true)).toEqual({ added: 0, deleted: 0, untracked: 0 })
    expect(index.getNodeDiffStats('/repo/src/a.ts', false)).toMatchObject({ added: 5, deleted: 1 })
    expect(index.hasChanges('/repo/src/deep')).toBe(true)
    expect(index.hasChanges('/repo/docs')).toBe(false)
    // The name of a directory is no prefix of another name.
    expect(index.hasChanges('/repo/sr')).toBe(false)
    dispose()
  }))

  // Git reports a whole new directory as one entry with a slash at the end, and none of its files.
  it('marks each directory below an untracked one as changed', () => createRoot((dispose) => {
    const index = createGitStatusIndex(() => [entry('vendor/lib/', { unstagedStatus: GitFileStatusCode.UNTRACKED })], relToRepo)
    expect(index.getNodeDiffStats('/repo/vendor', true)).toEqual({ added: 0, deleted: 0, untracked: 1 })
    expect(index.getNodeDiffStats('/repo/vendor/lib', true)).toEqual({ added: 0, deleted: 0, untracked: 1 })
    expect(index.getNodeDiffStats('/repo/vendor/lib/a/b', true)).toEqual({ added: 0, deleted: 0, untracked: 1 })
    expect(index.hasChanges('/repo/vendor/lib/a/b')).toBe(true)
    expect(index.hasChanges('/repo/vendor/library')).toBe(false)
    expect(index.hasChanges('/repo/other/lib')).toBe(false)
    dispose()
  }))

  it('knows nothing about a path outside of the checkout', () => createRoot((dispose) => {
    const index = createGitStatusIndex(() => [entry('a.ts', { linesAdded: 1 })], relToRepo)
    expect(index.getFileStatus('/other/a.ts')).toBeUndefined()
    expect(index.getNodeDiffStats('/other', true)).toEqual({ added: 0, deleted: 0, untracked: 0 })
    expect(index.getNodeDiffStats('/other/a.ts', false)).toEqual({ added: 0, deleted: 0, untracked: 0 })
    expect(index.hasChanges('/other')).toBe(false)
    dispose()
  }))

  it('follows the list of files', () => createRoot((dispose) => {
    const [files, setFiles] = createSignal([entry('src/a.ts', { linesAdded: 1 })])
    const index = createGitStatusIndex(files, relToRepo)
    expect(index.getFileStatus('/repo/src/a.ts')).toMatchObject({ path: 'src/a.ts' })
    expect(index.getNodeDiffStats('/repo/src', true).added).toBe(1)
    setFiles([])
    expect(index.getFileStatus('/repo/src/a.ts')).toBeUndefined()
    expect(index.getNodeDiffStats('/repo/src', true).added).toBe(0)
    expect(index.hasChanges('/repo')).toBe(false)
    dispose()
  }))
})
