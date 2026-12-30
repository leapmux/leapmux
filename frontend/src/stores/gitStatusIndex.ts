import type { DiffStats } from './repoGit'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import { createMemo } from 'solid-js'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { fileEntryToDiffStats, isUntrackedDirEntry, untrackedDirBasePath, ZERO_DIFF_STATS } from './repoGit'

/** What a tree of files shows about each of its rows. Every path is absolute. */
export interface GitStatusIndex {
  getFileStatus: (absPath: string) => GitFileStatusEntry | undefined
  getNodeDiffStats: (absPath: string, isDir: boolean) => DiffStats
  hasChanges: (dirPath: string) => boolean
}

/**
 * Index a list of changed files by their paths and by the directories above them.
 * `relToRepo` turns an absolute path into the form of `GitFileStatusEntry.path`, or answers null
 * for a path outside the checkout.
 */
export function createGitStatusIndex(
  files: () => readonly GitFileStatusEntry[],
  relToRepo: (absPath: string) => string | null,
): GitStatusIndex {
  const filesByPath = createMemo(() => new Map(files().map(file => [file.path, file] as const)))

  const getFileStatus = (absPath: string): GitFileStatusEntry | undefined => {
    const rel = relToRepo(absPath)
    if (rel === null)
      return undefined
    return filesByPath().get(rel)
  }

  const prefixIndex = createMemo(() => {
    const prefixStats = new Map<string, { added: number, deleted: number, untracked: number }>()
    const untrackedDirSet = new Set<string>()
    const dirStatsCache = new Map<string, { added: number, deleted: number, untracked: number }>()

    const bump = (key: string, f: GitFileStatusEntry, isUntracked: boolean) => {
      let s = prefixStats.get(key)
      if (!s) {
        s = { added: 0, deleted: 0, untracked: 0 }
        prefixStats.set(key, s)
      }
      if (isUntracked) {
        s.untracked++
      }
      else {
        s.added += f.linesAdded + f.stagedLinesAdded
        s.deleted += f.linesDeleted + f.stagedLinesDeleted
      }
    }

    for (const f of files()) {
      const isUntracked = f.unstagedStatus === GitFileStatusCode.UNTRACKED
      const isDirEntry = isUntrackedDirEntry(f.path)
      const basePath = untrackedDirBasePath(f.path)
      if (isDirEntry)
        untrackedDirSet.add(basePath)
      bump('', f, isUntracked)
      let i = 0
      while (i < basePath.length) {
        const next = basePath.indexOf('/', i)
        if (next === -1) {
          bump(basePath, f, isUntracked)
          break
        }
        bump(basePath.slice(0, next), f, isUntracked)
        i = next + 1
      }
    }
    return { prefixStats, untrackedDirSet, dirStatsCache }
  })

  const untrackedAncestorMatches = (relDir: string, untrackedDirSet: Set<string>): number => {
    if (untrackedDirSet.size === 0)
      return 0
    let n = 0
    let i = relDir.lastIndexOf('/')
    while (i > 0) {
      if (untrackedDirSet.has(relDir.slice(0, i)))
        n++
      i = relDir.lastIndexOf('/', i - 1)
    }
    return n
  }

  const lookupDirStats = (relDir: string) => {
    const { prefixStats, untrackedDirSet, dirStatsCache } = prefixIndex()
    const cached = dirStatsCache.get(relDir)
    if (cached)
      return cached
    const base = prefixStats.get(relDir) ?? ZERO_DIFF_STATS
    const extraUntracked = untrackedAncestorMatches(relDir, untrackedDirSet)
    const result = extraUntracked === 0
      ? base
      : { added: base.added, deleted: base.deleted, untracked: base.untracked + extraUntracked }
    dirStatsCache.set(relDir, result)
    return result
  }

  const getNodeDiffStats = (absPath: string, isDir: boolean) => {
    if (isDir) {
      const relDir = relToRepo(absPath)
      return relDir === null
        ? ZERO_DIFF_STATS
        : lookupDirStats(relDir)
    }
    const entry = getFileStatus(absPath)
    return entry
      ? fileEntryToDiffStats(entry)
      : ZERO_DIFF_STATS
  }

  const hasChanges = (dirPath: string): boolean => {
    const relDir = relToRepo(dirPath)
    if (relDir === null)
      return false
    const { prefixStats, untrackedDirSet } = prefixIndex()
    return prefixStats.has(relDir) || untrackedAncestorMatches(relDir, untrackedDirSet) > 0
  }

  return { getFileStatus, getNodeDiffStats, hasChanges }
}
