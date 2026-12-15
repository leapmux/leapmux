/// <reference types="vitest/globals" />
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { KEY_WORKSPACE_MRU, localStorageGet, localStorageHas, localStorageSet, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { kvWriteEpoch } from '~/lib/browserStorageDb'
import { addTestTab, TEST_USER_ID, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { createWorkspaceSwitcher, MAX_WORKSPACE_MRU, pruneWorkspaceMru, readWorkspaceMru, removeWorkspaceFromMru, touchWorkspaceMru } from './workspaceSwitcher'

/**
 * What switching workspaces still does.
 *
 * It used to snapshot the outgoing workspace's whole tab + layout state into
 * the registry, in a strict order, because the active store was about to be
 * wiped. Those tests are gone with the behaviour: nothing is wiped, every
 * workspace's tabs stay derived from the projection, and switching only changes
 * which slice the shell renders.
 *
 * One thing survives: persisting workspace MRU order. Terminal scrollback
 * used to be flushed here too; it now rides `disposeTerminalInstance`, so its
 * coverage lives in `TerminalView.test.tsx` alongside the other teardown paths.
 */

function setup() {
  const stores = createTestTabStores('ws-test')
  const active: Array<string | null> = []
  const switchWorkspace = createWorkspaceSwitcher({
    setActiveWorkspaceId: next => active.push(next),
  })
  return { ...stores, switchWorkspace, active }
}

describe('createWorkspaceSwitcher', () => {
  it('persists workspaces in deduplicated MRU order and skips redundant writes on duplicate head switch', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const { switchWorkspace } = setup()
        switchWorkspace('w1')
        switchWorkspace('w2')
        switchWorkspace('w3')
        switchWorkspace('w2')
        expect(readWorkspaceMru()).toEqual(['w2', 'w3', 'w1'])
        expect(localStorageGet<string[]>(KEY_WORKSPACE_MRU)).toEqual(['w2', 'w3', 'w1'])

        const epoch = kvWriteEpoch()
        switchWorkspace('w2')
        expect(kvWriteEpoch()).toBe(epoch)
        dispose()
      })
    })
  })

  // The switcher no longer takes a user id: browserStorage scopes every key to
  // the signed-in account, so two accounts keep their own MRU list without any
  // caller threading an id through.
  it('keeps each account on its own key', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const { switchWorkspace } = setup()
        switchWorkspace('w1')

        setStorageAccountForTests('bob')
        switchWorkspace('w2')
        expect(readWorkspaceMru()).toEqual(['w2'])

        setStorageAccountForTests(TEST_USER_ID)
        expect(readWorkspaceMru()).toEqual(['w1'])
        dispose()
      })
    })
  })

  it('clears the active signal without wiping persisted MRU when the selection is cleared', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        try {
          const { switchWorkspace, active } = setup()
          switchWorkspace('w1')
          switchWorkspace('w2')
          switchWorkspace(null)
          expect(active.at(-1)).toBeNull()
          expect(localStorageHas(KEY_WORKSPACE_MRU)).toBe(true)
          expect(readWorkspaceMru()).toEqual(['w2', 'w1'])
        }
        finally {
          dispose()
        }
      })
    })
  })

  // Replaces 'writes nothing when the user is not restored yet'. That case
  // guarded a blank user id keying the write to a name no later read could
  // reconstruct; the id is no longer part of the name, so the guard is gone and
  // the namespace enforces the same thing one level down -- loudly, because
  // AppShell only ever builds this switcher inside AuthGuard.
  it('throws rather than writing when no account is set', () => {
    withTestLayoutBridge(() => {
      createRoot((dispose) => {
        const { switchWorkspace, active } = setup()
        resetStorageAccountForTests()
        expect(() => switchWorkspace('w1')).toThrow(/No storage account is set/)
        // The signal still flipped: the write is the last statement.
        expect(active).toEqual(['w1'])
        setStorageAccountForTests(TEST_USER_ID)
        dispose()
      })
    })
  })

  it('does not touch tabs when switching to the workspace already active', () => {
    withTestLayoutBridge((harness) => {
      createRoot((dispose) => {
        const { switchWorkspace, view, active } = setup()
        addTestTab({
          type: TabType.AGENT,
          id: 'a1',
          tileId: harness.rootTileId,
          position: 'M',
        })
        switchWorkspace(harness.workspaceId)
        switchWorkspace(harness.workspaceId)

        expect(active).toEqual([harness.workspaceId, harness.workspaceId])
        // The tab is still there. Under the old design this is where a
        // mis-ordered snapshot could clobber the outgoing workspace's tabs.
        expect(view.forWorkspace(harness.workspaceId).map(t => t.id)).toEqual(['a1'])
        dispose()
      })
    })
  })
})

describe('readWorkspaceMru', () => {
  it('sanitizes corrupt, non-array, empty, non-string, and duplicate entries', () => {
    localStorageSet(KEY_WORKSPACE_MRU, 'bad')
    expect(readWorkspaceMru()).toEqual([])

    localStorageSet(KEY_WORKSPACE_MRU, ['', 'w1', 42, 'w1', 'w2', null])
    expect(readWorkspaceMru()).toEqual(['w1', 'w2'])
  })
})

describe('touchWorkspaceMru', () => {
  it('ignores an empty workspace id without writing', () => {
    localStorageSet(KEY_WORKSPACE_MRU, ['w1'])
    const epoch = kvWriteEpoch()
    touchWorkspaceMru('')
    expect(kvWriteEpoch()).toBe(epoch)
    expect(readWorkspaceMru()).toEqual(['w1'])
  })

  it('caps the list at MAX_WORKSPACE_MRU most recent entries', () => {
    for (let i = 1; i <= MAX_WORKSPACE_MRU + 5; i++)
      touchWorkspaceMru(`w-${i}`)
    const mru = readWorkspaceMru()
    expect(mru).toHaveLength(MAX_WORKSPACE_MRU)
    expect(mru[0]).toBe(`w-${MAX_WORKSPACE_MRU + 5}`)
    expect(mru[mru.length - 1]).toBe('w-6')
  })
})

describe('removeWorkspaceFromMru', () => {
  it('skips writes for absent ids, removes matching ids, and deletes the key when empty', () => {
    localStorageSet(KEY_WORKSPACE_MRU, ['w2', 'w1'])

    const epochBefore = kvWriteEpoch()
    removeWorkspaceFromMru(['w9'])
    expect(kvWriteEpoch()).toBe(epochBefore)
    expect(readWorkspaceMru()).toEqual(['w2', 'w1'])

    removeWorkspaceFromMru(['w2'])
    expect(readWorkspaceMru()).toEqual(['w1'])

    removeWorkspaceFromMru(['w1'])
    expect(localStorageHas(KEY_WORKSPACE_MRU)).toBe(false)
  })

  it('is a no-op without writing when given an empty list or when the key is absent', () => {
    const epochAbsent = kvWriteEpoch()
    removeWorkspaceFromMru([])
    removeWorkspaceFromMru(['w1'])
    expect(kvWriteEpoch()).toBe(epochAbsent)
    expect(localStorageHas(KEY_WORKSPACE_MRU)).toBe(false)

    localStorageSet(KEY_WORKSPACE_MRU, ['w1'])
    const epochPopulated = kvWriteEpoch()
    removeWorkspaceFromMru([])
    expect(kvWriteEpoch()).toBe(epochPopulated)
    expect(readWorkspaceMru()).toEqual(['w1'])
  })
})

describe('pruneWorkspaceMru', () => {
  it('retains only live ids, skips writes when unchanged, and deletes the key when empty', () => {
    const epochAbsent = kvWriteEpoch()
    pruneWorkspaceMru(new Set(['w1']))
    expect(kvWriteEpoch()).toBe(epochAbsent)

    localStorageSet(KEY_WORKSPACE_MRU, ['w3', 'w2', 'w1'])

    const epochBefore = kvWriteEpoch()
    pruneWorkspaceMru(new Set(['w1', 'w2', 'w3', 'w4']))
    expect(kvWriteEpoch()).toBe(epochBefore)

    pruneWorkspaceMru(new Set(['w1', 'w3']))
    expect(readWorkspaceMru()).toEqual(['w3', 'w1'])

    pruneWorkspaceMru(new Set())
    expect(localStorageHas(KEY_WORKSPACE_MRU)).toBe(false)
  })
})
