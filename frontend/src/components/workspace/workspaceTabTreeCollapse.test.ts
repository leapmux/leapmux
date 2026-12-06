import { beforeEach, describe, expect, it } from 'vitest'
import {
  isWorkspaceTreeRowCollapsed,
  resetWorkspaceTreeCollapseForTests,
  setWorkspaceTreeRowsCollapsed,
  toggleWorkspaceTreeRowCollapsed,
  workspaceTreeCollapsed,
} from './workspaceTabTreeCollapse'

beforeEach(() => {
  sessionStorage.clear()
  resetWorkspaceTreeCollapseForTests()
})

describe('workspaceTabTreeCollapse', () => {
  it('toggles individual rows and isolates state per workspace', () => {
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)

    toggleWorkspaceTreeRowCollapsed('ws-a', 'place-1')
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(true)
    expect(isWorkspaceTreeRowCollapsed('ws-b', 'place-1')).toBe(false)

    toggleWorkspaceTreeRowCollapsed('ws-a', 'place-1')
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'place-1')).toBe(false)
  })

  it('sets multiple rows at once and ignores empty or already-matching bulk updates', () => {
    setWorkspaceTreeRowsCollapsed('ws-a', [], true)
    expect(workspaceTreeCollapsed('ws-a')).toEqual({})

    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], true)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p1')).toBe(true)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p2')).toBe(true)

    const snapshot = workspaceTreeCollapsed('ws-a')
    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], true)
    expect(workspaceTreeCollapsed('ws-a')).toBe(snapshot)

    setWorkspaceTreeRowsCollapsed('ws-a', ['p1', 'p2'], false)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p1')).toBe(false)
    expect(isWorkspaceTreeRowCollapsed('ws-a', 'p2')).toBe(false)
  })
})
