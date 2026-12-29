import { describe, expect, it } from 'vitest'
import { bootstrapWatchdogKey, isShellReady } from './shellReady'

const base = {
  workspacesLoaded: true,
  sectionsLoaded: true,
  workspaceCount: 1,
  workspaceError: null as string | null,
  activeWorkspaceId: 'ws-1' as string | null,
  centerReady: false,
  bootstrapTimedOut: false,
  startingWorkspace: false,
}

describe('isShellReady', () => {
  it('stays false until both lists have completed an attempt', () => {
    expect(isShellReady({ ...base, workspacesLoaded: false, centerReady: true })).toBe(false)
    expect(isShellReady({ ...base, sectionsLoaded: false, centerReady: true })).toBe(false)
  })

  it('becomes true when the active workspace centre is ready', () => {
    expect(isShellReady({ ...base, centerReady: true })).toBe(true)
  })

  it('becomes true when the CRDT bootstrap watchdog fires', () => {
    expect(isShellReady({ ...base, bootstrapTimedOut: true })).toBe(true)
  })

  it('becomes true for a genuine empty workspace list', () => {
    expect(isShellReady({
      ...base,
      workspaceCount: 0,
      activeWorkspaceId: null,
      centerReady: false,
    })).toBe(true)
  })

  it('stays false when the list is empty but a stale active id remains', () => {
    expect(isShellReady({
      ...base,
      workspaceCount: 0,
      activeWorkspaceId: 'ws-stale',
      centerReady: false,
    })).toBe(false)
  })

  it('becomes true when the list failed and nothing is selected', () => {
    expect(isShellReady({
      ...base,
      workspaceCount: 0,
      workspaceError: 'Failed to load workspaces',
      activeWorkspaceId: null,
      centerReady: false,
    })).toBe(true)
  })

  it('stays false in the pre-adopt gap: workspaces exist but no id is selected yet', () => {
    expect(isShellReady({
      ...base,
      workspaceCount: 2,
      activeWorkspaceId: null,
      centerReady: false,
    })).toBe(false)
  })

  it('stays false while an active workspace waits on its CRDT tree', () => {
    expect(isShellReady({
      ...base,
      activeWorkspaceId: 'ws-1',
      centerReady: false,
      bootstrapTimedOut: false,
    })).toBe(false)
  })

  it('keeps the overlay when a list error leaves an active id without a ready centre', () => {
    // A hub blip must not yank the user off a workspace they were on; the
    // shell stays under the overlay until centreReady or the watchdog.
    expect(isShellReady({
      ...base,
      workspaceError: 'Failed to load workspaces',
      activeWorkspaceId: 'ws-1',
      centerReady: false,
    })).toBe(false)
  })
})

describe('bootstrapWatchdogKey', () => {
  const watchdogBase = {
    workspacesLoaded: true,
    sectionsLoaded: true,
    workspaceCount: 1,
    workspaceError: null as string | null,
    activeWorkspaceId: 'ws-1' as string | null,
    workspaceReady: false,
    centerReady: false,
    startingWorkspace: false,
  }

  it('returns null while the launcher without a workspace shows on purpose', () => {
    const starting = { ...watchdogBase, workspaceCount: 2, activeWorkspaceId: null, startingWorkspace: true }
    expect(isShellReady({ ...starting, workspacesLoaded: false, bootstrapTimedOut: false })).toBe(false)
    expect(isShellReady({ ...starting, sectionsLoaded: false, bootstrapTimedOut: false })).toBe(false)
    expect(isShellReady({ ...starting, bootstrapTimedOut: false })).toBe(true)
    expect(bootstrapWatchdogKey(starting)).toBeNull()
  })

  it('returns null while lists are still loading and no workspace is selected', () => {
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspacesLoaded: false,
      activeWorkspaceId: null,
    })).toBeNull()
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      sectionsLoaded: false,
      activeWorkspaceId: null,
    })).toBeNull()
  })

  it('arms for an active workspace whose CRDT tree has not arrived yet', () => {
    expect(bootstrapWatchdogKey(watchdogBase)).toBe('ws-1')
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      activeWorkspaceId: 'ws-2',
    })).toBe('ws-2')
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspacesLoaded: false,
    })).toBe('ws-1')
  })

  it('arms when workspaces exist but no activeWorkspaceId has been adopted yet', () => {
    const key = bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceCount: 2,
      activeWorkspaceId: null,
      workspaceReady: false,
      centerReady: false,
    })
    expect(key).not.toBeNull()
    // Count refreshes while still waiting must keep the same key so the timer
    // is not continuously reset.
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceCount: 3,
      activeWorkspaceId: null,
      workspaceReady: false,
      centerReady: false,
    })).toBe(key)
  })

  it('arms when an active id has its CRDT tree but is absent from the workspace list', () => {
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceCount: 0,
      activeWorkspaceId: 'ws-stale',
      workspaceReady: true,
      centerReady: false,
    })).toBe('ws-stale')
  })

  it('returns null once the shell is ready without timing out', () => {
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceReady: true,
      centerReady: true,
    })).toBeNull()
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceCount: 0,
      activeWorkspaceId: null,
      workspaceReady: false,
      centerReady: false,
    })).toBeNull()
    expect(bootstrapWatchdogKey({
      ...watchdogBase,
      workspaceCount: 0,
      workspaceError: 'Failed to load workspaces',
      activeWorkspaceId: null,
      workspaceReady: false,
      centerReady: false,
    })).toBeNull()
  })

  // Structural guarantee: whenever both lists have loaded and BootSplash is
  // holding on Restoring tabs, the watchdog must be armed.
  it('arms for every post-list state where isShellReady is false', () => {
    for (const workspaceCount of [0, 2]) {
      for (const workspaceError of [null, 'Failed to load workspaces']) {
        for (const activeWorkspaceId of [null, 'ws-1']) {
          for (const workspaceReady of [false, true]) {
            for (const centerReady of [false, true]) {
              for (const startingWorkspace of [false, true]) {
                const args = {
                  workspacesLoaded: true,
                  sectionsLoaded: true,
                  workspaceCount,
                  workspaceError,
                  activeWorkspaceId,
                  workspaceReady,
                  centerReady,
                  startingWorkspace,
                }
                const ready = isShellReady({ ...args, bootstrapTimedOut: false })
                if (!ready)
                  expect(bootstrapWatchdogKey(args)).not.toBeNull()
              }
            }
          }
        }
      }
    }
  })
})
