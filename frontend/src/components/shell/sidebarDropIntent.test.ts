import { describe, expect, it } from 'vitest'
import { resolveSidebarDropIntent } from './sidebarDropIntent'

describe('resolveSidebarDropIntent', () => {
  const facts = {
    source: 'tab',
    target: 'tab',
    anchor: '1:b',
    parentId: 'b',
    workspaceId: 'ws',
    sameWorkspace: true,
    archived: false,
    manual: true,
    siblings: true,
    sameRow: false,
    canParent: true,
    canDetach: true,
    canTransfer: true,
  } as const
  it.each([0, 0.2499, 0.25, 0.7499, 0.75, 0.999])('uses half-open edges at %s', (fraction) => {
    expect(resolveSidebarDropIntent({ ...facts, fraction })).toEqual(fraction >= 0.25 && fraction < 0.75
      ? { kind: 'parent', parentId: 'b' }
      : { kind: 'insert', anchor: '1:b', after: fraction >= 0.75 })
  })
  it.each([-1, NaN, 1, Infinity])('rejects an outside hit at %s', (fraction) => {
    expect(resolveSidebarDropIntent({ ...facts, fraction }).kind).toBe('blocked')
  })
  it('does not reinterpret an invalid gap as a parent move', () => {
    expect(resolveSidebarDropIntent({ ...facts, fraction: 0.2, siblings: false }).kind).toBe('blocked')
    expect(resolveSidebarDropIntent({ ...facts, fraction: 0.8, manual: false }).kind).toBe('blocked')
    expect(resolveSidebarDropIntent({ ...facts, fraction: 0.4, manual: false }).kind).toBe('parent')
    expect(resolveSidebarDropIntent({ ...facts, fraction: 0.5, archived: true })).toEqual({ kind: 'insert', anchor: '1:b', after: true })
    expect(resolveSidebarDropIntent({ ...facts, fraction: 0.499, canParent: false })).toMatchObject({ kind: 'insert', after: false })
  })
  it('restricts locations to peers and archived tabs to ordering', () => {
    const target = { ...facts, fraction: 0.5, target: 'location' } as const
    expect(resolveSidebarDropIntent({ ...target, source: 'location' })).toMatchObject({ kind: 'location', after: true })
    expect(resolveSidebarDropIntent({ ...target, source: 'location', sameWorkspace: false }).kind).toBe('blocked')
    expect(resolveSidebarDropIntent(target).kind).toBe('detach')
    expect(resolveSidebarDropIntent({ ...target, archived: true }).kind).toBe('blocked')
    expect(resolveSidebarDropIntent({ ...target, target: 'workspace', sameWorkspace: false }).kind).toBe('transfer')
    expect(resolveSidebarDropIntent({ ...target, target: 'workspace', sameWorkspace: false, archived: true }).kind).toBe('blocked')
  })
})
