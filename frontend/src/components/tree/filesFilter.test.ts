import { describe, expect, it } from 'vitest'
import {
  buildMatchingAncestorPaths,
  filterFiles,
  findSubstringSpans,
  splitHighlightSegments,
} from './filesFilter'

describe('findSubstringSpans', () => {
  it('returns empty for an empty or whitespace-only query', () => {
    expect(findSubstringSpans('src/session.go', '')).toEqual([])
    expect(findSubstringSpans('src/session.go', '   ')).toEqual([])
  })

  it('finds case-insensitive non-overlapping matches', () => {
    expect(findSubstringSpans('AuthService/auth.ts', 'AUTH')).toEqual([
      { start: 0, end: 4 },
      { start: 12, end: 16 },
    ])
  })

  it('matches regex and glob metacharacters literally', () => {
    expect(findSubstringSpans('routes/[id].tsx', '[id]')).toEqual([
      { start: 7, end: 11 },
    ])
    expect(findSubstringSpans('a*b?c+d.ts', '*b?c+')).toEqual([
      { start: 1, end: 6 },
    ])
  })

  it('returns empty when the query does not match', () => {
    expect(findSubstringSpans('src/app.ts', 'missing')).toEqual([])
  })
})

describe('splitHighlightSegments', () => {
  it('splits matched and unmatched spans in order', () => {
    expect(splitHighlightSegments('routes/[id].tsx', '[ID]')).toEqual([
      { text: 'routes/', matched: false },
      { text: '[id]', matched: true },
      { text: '.tsx', matched: false },
    ])
  })

  it('returns a single unhighlighted segment when nothing matches', () => {
    expect(splitHighlightSegments('README.md', 'xyz')).toEqual([
      { text: 'README.md', matched: false },
    ])
  })
})

describe('filterFiles', () => {
  const entries = [
    { path: 'backend/internal/auth/session.go' },
    { path: 'routes/[id].tsx' },
    { path: 'README.md' },
  ]

  it('returns the input array unchanged for an empty query', () => {
    expect(filterFiles(entries, '')).toBe(entries)
    expect(filterFiles(entries, '   ')).toBe(entries)
  })

  it('filters case-insensitively across full paths and bracketed filenames', () => {
    expect(filterFiles(entries, 'AUTH/SESS')).toEqual([entries[0]])
    expect(filterFiles(entries, '[id].tsx')).toEqual([entries[1]])
    expect(filterFiles(entries, 'nonexistent')).toEqual([])
  })
})

describe('buildMatchingAncestorPaths', () => {
  it('collects every intermediate directory between root and matched files', () => {
    const ancestors = buildMatchingAncestorPaths(
      ['backend/internal/auth/session.go', 'routes/[id].tsx', 'README.md', 'untracked/'],
      '/repo',
      'posix',
    )
    expect([
      ...ancestors,
    ].toSorted()).toEqual([
      '/repo/backend',
      '/repo/backend/internal',
      '/repo/backend/internal/auth',
      '/repo/routes',
    ])
  })

  it('returns an empty set for an empty list or empty root', () => {
    expect(buildMatchingAncestorPaths([], '/repo', 'posix').size).toBe(0)
    expect(buildMatchingAncestorPaths(['a/b.ts'], '', 'posix').size).toBe(0)
  })
})
