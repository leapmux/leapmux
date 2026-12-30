import type { FolderRepository, WorkspaceGroupKey } from './workspaceGroups'
import { describe, expect, it } from 'vitest'
import { anchorInGroup, groupWorkspaces, workspaceGroupKey } from './workspaceGroups'

describe('workspaceGroupKey', () => {
  it.each<[string, FolderRepository[], WorkspaceGroupKey]>([
    ['one repository', ['a', 'a'], 'repository:a'],
    ['one repository and a folder outside of Git', ['a', null], 'repository:a'],
    ['one repository and a folder that nobody knows', [undefined, 'a'], 'repository:a'],
    ['two repositories', ['a', null, 'b'], 'several'],
    ['only folders outside of Git', [null, null], 'none'],
    ['no folder', [], 'none'],
    ['only folders that nobody knows', [undefined], 'unknown'],
    ['a folder that nobody knows beside one outside of Git', [null, undefined], 'unknown'],
  ])('is right for %s', (_, folders, key) => {
    expect(workspaceGroupKey(folders)).toBe(key)
  })
})

describe('groupWorkspaces', () => {
  const keys: Record<string, WorkspaceGroupKey> = { a: 'unknown', b: 'repository:z', c: 'none', d: 'repository:x', e: 'several', f: 'repository:z', g: 'repository:y' }
  const names: Record<string, string> = { x: 'zebra', y: 'Alpha', z: 'mid' }

  it('puts the repositories by their names first, and keeps the order inside of each group', () => {
    const groups = groupWorkspaces(['a', 'f', 'b', 'c', 'd', 'e', 'g'], id => keys[id]!, key => names[key]!)
    expect(groups.map(group => [group.name, group.workspaceIds])).toEqual([
      ['Alpha', ['g']],
      ['mid', ['f', 'b']],
      ['zebra', ['d']],
      ['Several repositories', ['e']],
      ['No repository', ['c']],
      ['Repository not known', ['a']],
    ])
    expect(groups[1]!.key).toBe('repository:z')
  })

  it('has no empty group', () => {
    expect(groupWorkspaces([], () => 'none', key => key)).toEqual([])
    expect(groupWorkspaces(['a'], () => 'none', key => key)).toEqual([{ key: 'none', name: 'No repository', workspaceIds: ['a'] }])
  })
})

describe('anchorInGroup', () => {
  const rows = ['a', 'b', 'c', 'd']
  it.each<[string, string, string, ReturnType<typeof anchorInGroup>]>([
    ['down by one', 'a', 'b', { anchorWorkspaceId: 'b', afterAnchor: true }],
    ['down to the end', 'a', 'd', { anchorWorkspaceId: 'd', afterAnchor: true }],
    ['up by one', 'c', 'b', { anchorWorkspaceId: 'a', afterAnchor: true }],
    ['up to the top', 'd', 'a', { anchorWorkspaceId: 'a', afterAnchor: false }],
    ['onto itself', 'b', 'b', undefined],
    ['to another group', 'b', 'x', undefined],
    ['from another group', 'x', 'b', undefined],
  ])('finds the place for a drop %s', (_, dragged, target, anchor) => {
    expect(anchorInGroup(rows, dragged, target)).toEqual(anchor)
  })
})
