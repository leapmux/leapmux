import { describe, expect, it } from 'vitest'
import {
  buildMatchingAncestorPaths,
  filterFiles,
  splitHighlightSegments,
} from './filesFilter'

describe('splitHighlightSegments', () => {
  it('returns a single unhighlighted segment for empty or whitespace-only queries', () => {
    expect(splitHighlightSegments('src/session.go', '')).toEqual([
      { text: 'src/session.go', matched: false },
    ])
    expect(splitHighlightSegments('src/session.go', '   ')).toEqual([
      { text: 'src/session.go', matched: false },
    ])
  })

  it('splits case-insensitive non-overlapping matches in order', () => {
    expect(splitHighlightSegments('AuthService/auth.ts', 'AUTH')).toEqual([
      { text: 'Auth', matched: true },
      { text: 'Service/', matched: false },
      { text: 'auth', matched: true },
      { text: '.ts', matched: false },
    ])
  })

  it('matches regex and glob metacharacters literally', () => {
    expect(splitHighlightSegments('routes/[id].tsx', '[ID]')).toEqual([
      { text: 'routes/', matched: false },
      { text: '[id]', matched: true },
      { text: '.tsx', matched: false },
    ])
    expect(splitHighlightSegments('a*b?c+d.ts', '*b?c+')).toEqual([
      { text: 'a', matched: false },
      { text: '*b?c+', matched: true },
      { text: 'd.ts', matched: false },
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
