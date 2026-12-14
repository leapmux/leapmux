import { describe, expect, it } from 'vitest'
import {
  deserializeCache,
  deserializeExpandedPaths,
  DIRECTORY_TREE_STATE_VERSION,
  formatTruncationNotice,
  isDescendantPath,
  samePath,
  sameTreeEntries,
  serializeCache,
  serializeExpandedPaths,
  visibleSortedChildren,
} from './directoryTreeState'

function node(path: string, over: Partial<{ displayName: string, isDir: boolean, hidden: boolean, size: number, modTime: string }> = {}) {
  return {
    path,
    displayName: over.displayName ?? path.split('/').pop()!,
    isDir: over.isDir ?? false,
    hidden: over.hidden ?? false,
    size: over.size ?? 0,
    modTime: over.modTime ?? '2026-01-01T00:00:00Z',
  }
}

describe('isDescendantPath', () => {
  it('accepts a path strictly under the parent', () => {
    expect(isDescendantPath('/a/b', '/a', 'posix')).toBe(true)
    expect(isDescendantPath('/a/b/c', '/a', 'posix')).toBe(true)
  })

  // A node never counts as its own descendant: the reveal effect uses this to
  // decide what to auto-expand, and a node must not expand itself.
  it('refuses the parent itself and a sibling', () => {
    expect(isDescendantPath('/a', '/a', 'posix')).toBe(false)
    expect(isDescendantPath('/ab', '/a', 'posix')).toBe(false)
  })

  /**
   * `PathInput` submits whatever the user typed, so a win32 selection reaches
   * the tree spelled `C:/Users/alice` while the worker's listings spell it
   * `C:\Users\alice`. An un-normalized comparison answers "not under", which
   * collapses the whole reveal.
   */
  it('normalizes separators and case on win32', () => {
    expect(isDescendantPath('C:/Users/alice', 'C:\\Users', 'win32')).toBe(true)
    expect(isDescendantPath('c:\\users\\alice', 'C:\\Users', 'win32')).toBe(true)
  })

  // `\` is a legal character in a POSIX file name, so it is NOT a separator
  // there and `a\b` is one component.
  it('does not treat a backslash as a separator on posix', () => {
    expect(isDescendantPath('/a\\b', '/a', 'posix')).toBe(false)
  })
})

describe('samePath', () => {
  it('matches across win32 separator and case spellings', () => {
    expect(samePath('C:/Users', 'C:\\users', 'win32')).toBe(true)
  })

  it('is byte-exact on posix', () => {
    expect(samePath('/A', '/a', 'posix')).toBe(false)
    expect(samePath('/a', '/a', 'posix')).toBe(true)
  })
})

describe('sameTreeEntries', () => {
  it('reports identical content as unchanged', () => {
    expect(sameTreeEntries([
      node('/a/x'),
    ], [
      node('/a/x'),
    ])).toBe(true)
    expect(sameTreeEntries([], [])).toBe(true)
  })

  // size and modTime are in the comparison because the tree SORTS and DISPLAYS
  // them: a file whose contents changed but whose name did not would otherwise
  // keep its stale size and its stale position under a size sort.
  it('reports a changed size or modTime as changed', () => {
    expect(sameTreeEntries([
      node('/a/x', { size: 1 }),
    ], [
      node('/a/x', { size: 2 }),
    ])).toBe(false)
    expect(sameTreeEntries(
      [
        node('/a/x', { modTime: '2026-01-01T00:00:00Z' }),
      ],
      [
        node('/a/x', { modTime: '2026-02-01T00:00:00Z' }),
      ],
    )).toBe(false)
  })

  it('reports a different length or a different path as changed', () => {
    expect(sameTreeEntries([
      node('/a/x'),
    ], [
      node('/a/x'),
      node('/a/y'),
    ])).toBe(false)
    expect(sameTreeEntries([
      node('/a/x'),
    ], [
      node('/a/y'),
    ])).toBe(false)
  })
})

describe('serializeExpandedPaths and deserializeExpandedPaths', () => {
  it('round-trips sorted expanded paths, skips falsy/empty entries, and omits rootPath when provided', () => {
    const serialized = serializeExpandedPaths({
      '/a/z': true,
      '/a': true,
      '/a/closed': false,
      '': true,
    })
    expect(serialized).toEqual(['/a', '/a/z'])
    expect(serializeExpandedPaths({ '/a': true, '/a/z': true }, '/a')).toEqual(['/a/z'])
    expect(serializeExpandedPaths({ '/a': true }, '/a')).toEqual([])
    expect(deserializeExpandedPaths(serialized)).toEqual({
      '/a': true,
      '/a/z': true,
    })
  })

  it('preserves an explicitly collapsed root as an empty map while rejecting non-arrays', () => {
    expect(deserializeExpandedPaths([])).toEqual({})
    expect(deserializeExpandedPaths(undefined)).toBeNull()
    expect(deserializeExpandedPaths({ '/a': true })).toBeNull()
    expect(deserializeExpandedPaths(['/a', '', 42, '/b'])).toEqual({
      '/a': true,
      '/b': true,
    })
  })
})

describe('serializeCache and deserializeCache', () => {
  const state = {
    expandedPaths: { '/a': true },
    childrenCache: {
      '/a': [
        node('/a/x'),
      ],
    },
    truncatedDirs: { '/a': 300 },
  }

  it('round-trips a payload at the current version', () => {
    expect(deserializeCache(serializeCache(state, '', 'posix')))
      .toEqual({
        childrenCache: state.childrenCache,
        truncatedDirs: state.truncatedDirs,
      })
  })

  it('discards a payload stamped with another version', () => {
    const stored = serializeCache(state, '', 'posix')
    expect(deserializeCache({ ...stored, v: DIRECTORY_TREE_STATE_VERSION + 1 })).toBeNull()
    // An absent `v` and an explicit `v: undefined` read the same in the version
    // check, and the typed shape can only express the absent form.
    const { v, ...unstamped } = stored
    expect(v).toBe(DIRECTORY_TREE_STATE_VERSION)
    expect(deserializeCache(unstamped)).toBeNull()
    expect(deserializeCache(undefined)).toBeNull()
  })

  it('keeps the listings of expanded directories only', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true, '/a/open': true },
      childrenCache: {
        '/a': [
          node('/a/open'),
          node('/a/closed'),
        ],
        '/a/open': [
          node('/a/open/x'),
        ],
        '/a/closed': [
          node('/a/closed/y'),
        ],
      },
      truncatedDirs: { '/a/open': 900, '/a/closed': 700 },
    }, '', 'posix')
    expect(Object.keys(stored.childrenCache)).toEqual(['/a', '/a/open'])
    expect(stored.truncatedDirs).toEqual({ '/a/open': 900 })
  })

  // A reveal lists its target without expanding it, so a restore without that
  // listing would fetch it again.
  it('keeps the listing of the reveal target beside the expanded ones', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true },
      childrenCache: {
        '/a': [
          node('/a/target'),
        ],
        '/a/target': [
          node('/a/target/x'),
        ],
        '/a/other': [],
      },
      truncatedDirs: { '/a/target': 400, '/a/other': 300 },
    }, '/a/target', 'posix')
    expect(Object.keys(stored.childrenCache)).toEqual(['/a', '/a/target'])
    expect(stored.truncatedDirs).toEqual({ '/a/target': 400 })
  })

  // The cache spells a path as the worker lists it, and a typed target need
  // not match that spelling.
  it('finds the listing of a reveal target spelled another way on win32', () => {
    const stored = serializeCache({
      expandedPaths: { 'C:\\': true },
      childrenCache: {
        'C:\\': [
          node('C:\\Users'),
        ],
        'C:\\Users\\Alice': [
          node('C:\\Users\\Alice\\proj'),
        ],
      },
      truncatedDirs: {},
    }, 'c:/users/alice', 'win32')
    expect(Object.keys(stored.childrenCache)).toEqual(['C:\\', 'C:\\Users\\Alice'])
  })

  // `/A` and `/a` are two directories on posix.
  it('matches the reveal target byte for byte on posix', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true },
      childrenCache: {
        '/a': [],
        '/a/Target': [],
      },
      truncatedDirs: {},
    }, '/a/target', 'posix')
    expect(Object.keys(stored.childrenCache)).toEqual(['/a'])
  })

  it('keeps no extra listing for a reveal target that the cache does not hold', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true },
      childrenCache: {
        '/a': [],
        '/a/other': [],
      },
      truncatedDirs: {},
    }, '/a/target', 'posix')
    expect(Object.keys(stored.childrenCache)).toEqual(['/a'])
  })

  // An expanded target is kept once, not twice.
  it('keeps an expanded reveal target once', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true, '/a/target': true },
      childrenCache: {
        '/a': [],
        '/a/target': [],
      },
      truncatedDirs: {},
    }, '/a/target', 'posix')
    expect(Object.keys(stored.childrenCache)).toEqual(['/a', '/a/target'])
  })

  it('stores no listing for an expanded directory that has none yet', () => {
    const stored = serializeCache({
      expandedPaths: { '/a': true },
      childrenCache: {},
      truncatedDirs: {},
    }, '', 'posix')
    expect(stored.childrenCache).toEqual({})
    expect(stored.truncatedDirs).toEqual({})
  })

  // The version answers "is this shape current"; this answers "is this value
  // well formed" -- for a hand edit, or a truncated write.
  it('drops a malformed directory but keeps the rest', () => {
    const restored = deserializeCache({
      v: DIRECTORY_TREE_STATE_VERSION,
      childrenCache: {
        '/a': [
          node('/a/x'),
        ],
        '/bad': 'nope' as never,
        '/partial': [
          { path: '/p' } as never,
        ],
      },
      truncatedDirs: {},
    })
    expect(Object.keys(restored!.childrenCache)).toEqual(['/a'])
  })
})

describe('formatTruncationNotice', () => {
  // The worker reports what the directory really held, so the notice gives the
  // size of what is hidden rather than only that something is.
  it('gives the real total when the worker sent one', () => {
    expect(formatTruncationNotice(256, 300, 'name')).toBe('256 of 300 entries, listing truncated')
  })

  // `total` is 0 for a listing restored from a cache written before the worker
  // sent it, so the notice falls back rather than claiming a total of zero.
  it('falls back to N+ when the total is unknown', () => {
    expect(formatTruncationNotice(256, 0, 'name')).toBe('256+ entries, listing truncated')
  })

  // The worker cuts BY NAME before stat-ing, so any other sort orders only
  // what survived that cut. The notice has to say so.
  it('says the cut came first for a non-name sort', () => {
    expect(formatTruncationNotice(256, 300, 'size')).toBe('256 of 300 entries, truncated by name before sorting')
  })
})

describe('visibleSortedChildren', () => {
  const byName = (a: { displayName: string }, b: { displayName: string }) => a.displayName.localeCompare(b.displayName)
  const all = [
    node('/a/c'),
    node('/a/.hidden'),
    node('/a/b'),
  ]

  it('drops hidden entries and sorts the rest', () => {
    expect(visibleSortedChildren([
      node('/a/c'),
      node('/a/.h', { hidden: true }),
      node('/a/b'),
    ], false, undefined, byName)
      .map(n => n.displayName)).toEqual(['b', 'c'])
  })

  it('keeps hidden entries when asked', () => {
    expect(visibleSortedChildren(all, true, undefined, byName)).toHaveLength(3)
  })

  // The git filter runs even when hidden files are shown, so a filtered tree
  // does not quietly widen when the user toggles hidden files on.
  it('applies the visibility filter even with hidden shown', () => {
    const visible = (p: string) => p !== '/a/c'
    expect(visibleSortedChildren(all, true, visible, byName).map(n => n.path)).not.toContain('/a/c')
  })

  it('does not mutate the input array', () => {
    const input = [
      node('/a/c'),
      node('/a/b'),
    ]
    visibleSortedChildren(input, true, undefined, byName)
    expect(input.map(n => n.displayName)).toEqual(['c', 'b'])
  })
})
