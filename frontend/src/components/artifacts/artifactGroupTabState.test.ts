import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { artifactGroupTabState, rootGroupSelection } from './artifactGroupTabState'
import { folderNodeKey, leafNodeKey, parseArtifactGroupNodeKey, selectionNodeKey } from './artifactGroupTreeState'

const LEAF = { kind: 'leaf', artifactId: 'a1', revisionId: 'r1', relativePath: 'a.md' } as const

describe('artifactGroupTabState', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('user-1')
  })
  afterEach(() => resetBrowserStorageForTests())

  it('starts on the overview of the group, with the group open in the tree', () => {
    const state = artifactGroupTabState('worker', 'start', 'g1')
    expect(state.selection()).toEqual(rootGroupSelection('g1'))
    expect(state.returnFolder()).toBe('g1')
    expect([...state.expanded()]).toEqual(['g1'])
    expect(state.treeOpen()).toBe(true)
    expect(state.galleryOrder()).toBeUndefined()
  })

  it('keeps one state for each tab, Worker and group', () => {
    artifactGroupTabState('worker', 'tab', 'g1').setSelection(LEAF)
    expect(artifactGroupTabState('worker', 'tab', 'g1').selection()).toEqual(LEAF)
    expect(artifactGroupTabState('worker', 'other-tab', 'g1').selection()).toEqual(rootGroupSelection('g1'))
    expect(artifactGroupTabState('other-worker', 'tab', 'g1').selection()).toEqual(rootGroupSelection('g1'))
    expect(artifactGroupTabState('worker', 'tab', 'g2').selection()).toEqual(rootGroupSelection('g2'))
  })

  it('gives a preview without a tab a new state each time', () => {
    artifactGroupTabState('worker', undefined, 'g1').setSelection(LEAF)
    expect(artifactGroupTabState('worker', undefined, 'g1').selection()).toEqual(rootGroupSelection('g1'))
  })

  it('forgets every state when another account signs in', () => {
    artifactGroupTabState('worker', 'account', 'g1').setSelection(LEAF)
    setStorageAccountForTests('user-2')
    expect(artifactGroupTabState('worker', 'account', 'g1').selection()).toEqual(rootGroupSelection('g1'))
    setStorageAccountForTests('user-1')
    expect(artifactGroupTabState('worker', 'account', 'g1').selection()).toEqual(rootGroupSelection('g1'))
  })

  it('drops the state that nobody used for the longest time after 64 tabs', () => {
    for (let index = 0; index < 64; index++)
      artifactGroupTabState('worker', `many-${index}`, 'g1').setSelection(LEAF)
    // A read counts as a use, so the second tab is now the oldest one.
    expect(artifactGroupTabState('worker', 'many-0', 'g1').selection()).toEqual(LEAF)
    artifactGroupTabState('worker', 'one-more', 'g1')
    expect(artifactGroupTabState('worker', 'many-0', 'g1').selection()).toEqual(LEAF)
    expect(artifactGroupTabState('worker', 'many-2', 'g1').selection()).toEqual(LEAF)
    expect(artifactGroupTabState('worker', 'many-1', 'g1').selection()).toEqual(rootGroupSelection('g1'))
  })
})

describe('artifact group node-key codec', () => {
  it('encodes and parses folder and leaf keys and rejects unknown prefixes or empty IDs', () => {
    expect(folderNodeKey('g-1')).toBe('group:g-1')
    expect(leafNodeKey('a-1')).toBe('artifact:a-1')
    expect(selectionNodeKey(rootGroupSelection('g-1'))).toBe('group:g-1')
    expect(selectionNodeKey(LEAF)).toBe('artifact:a1')

    expect(parseArtifactGroupNodeKey('group:g-1')).toEqual({ kind: 'folder', groupId: 'g-1' })
    expect(parseArtifactGroupNodeKey('artifact:a-1')).toEqual({ kind: 'leaf', artifactId: 'a-1' })
    expect(parseArtifactGroupNodeKey('group:')).toBeUndefined()
    expect(parseArtifactGroupNodeKey('artifact:')).toBeUndefined()
    expect(parseArtifactGroupNodeKey('other:x')).toBeUndefined()
    expect(parseArtifactGroupNodeKey('')).toBeUndefined()
  })
})
