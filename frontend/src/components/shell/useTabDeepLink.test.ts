import type { Tab } from '~/stores/tab.types'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { useTabDeepLink } from './useTabDeepLink'

function makeTab(id: string, workspaceId = 'ws-1'): Tab {
  return {
    type: TabType.TERMINAL,
    id,
    workspaceId,
    title: id,
  }
}

describe('useTabDeepLink', () => {
  it('waits until ready, reveals the target tab, and clears the tab query param', () => {
    let dispose!: () => void
    let tabId!: () => string | undefined
    let setReady!: (value: boolean) => void
    const tab2 = makeTab('tab-2', 'ws-2')
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()

    createRoot((d) => {
      dispose = d
      const [id, setId] = createSignal<string | undefined>('tab-2')
      const [ready, _setReady] = createSignal(false)
      tabId = id
      setReady = _setReady
      clearTabParam.mockImplementation(() => setId(undefined))

      useTabDeepLink({
        tabId: id,
        ready,
        findTab: candidate => (candidate === 'tab-2' ? tab2 : undefined),
        revealTab,
        clearTabParam,
      })
    })

    expect(revealTab).not.toHaveBeenCalled()
    expect(clearTabParam).not.toHaveBeenCalled()

    setReady(true)
    expect(revealTab).toHaveBeenCalledExactlyOnceWith(tab2)
    expect(clearTabParam).toHaveBeenCalledOnce()
    expect(tabId()).toBeUndefined()
    dispose()
  })

  it('loads an archived workspace for a tab not in active workspaces before revealing it', async () => {
    let dispose!: () => void
    let resolveLoad!: () => void
    const archivedTab = makeTab('tab-arch', 'ws-arch')
    const loadedTabs = new Map<string, Tab>()
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(() => new Promise<void>((resolve) => {
      resolveLoad = () => {
        loadedTabs.set(archivedTab.id, archivedTab)
        resolve()
      }
    }))

    createRoot((d) => {
      dispose = d
      const [tabId] = createSignal<string | undefined>('tab-arch')
      const [ready] = createSignal(true)

      useTabDeepLink({
        tabId,
        ready,
        findTab: id => loadedTabs.get(id),
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    expect(loadArchivedWorkspaceOfTab).toHaveBeenCalledExactlyOnceWith('tab-arch')
    expect(revealTab).not.toHaveBeenCalled()
    expect(clearTabParam).not.toHaveBeenCalled()

    resolveLoad()
    await Promise.resolve()

    expect(revealTab).toHaveBeenCalledExactlyOnceWith(archivedTab)
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()
  })

  it('clears the query param without revealing when the target tab does not exist', async () => {
    let dispose!: () => void
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(async () => {})

    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => 'tab-missing',
        ready: () => true,
        findTab: () => undefined,
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    await Promise.resolve()
    expect(loadArchivedWorkspaceOfTab).toHaveBeenCalledExactlyOnceWith('tab-missing')
    expect(revealTab).not.toHaveBeenCalled()
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()
  })

  it('clears a blank tab param without calling revealTab or archive lookup', () => {
    let dispose!: () => void
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(async () => {})

    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => '   ',
        ready: () => true,
        findTab: () => undefined,
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    expect(loadArchivedWorkspaceOfTab).not.toHaveBeenCalled()
    expect(revealTab).not.toHaveBeenCalled()
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()
  })

  it('ignores an in-flight archive lookup if the tab param changes before it finishes', async () => {
    let dispose!: () => void
    let resolveFirst!: () => void
    const tab2 = makeTab('tab-2', 'ws-2')
    const archivedTab1 = makeTab('tab-1', 'ws-arch')
    const loadedTabs = new Map<string, Tab>([['tab-2', tab2]])
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(() => new Promise<void>((resolve) => {
      resolveFirst = () => {
        loadedTabs.set(archivedTab1.id, archivedTab1)
        resolve()
      }
    }))

    let setTabId!: (next: string | undefined) => void
    createRoot((d) => {
      dispose = d
      const [tabId, _setTabId] = createSignal<string | undefined>('tab-1')
      setTabId = _setTabId
      useTabDeepLink({
        tabId,
        ready: () => true,
        findTab: id => loadedTabs.get(id),
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    setTabId('tab-2')
    expect(revealTab).toHaveBeenCalledExactlyOnceWith(tab2)
    expect(clearTabParam).toHaveBeenCalledOnce()

    resolveFirst()
    await Promise.resolve()
    expect(revealTab).toHaveBeenCalledTimes(1)
    expect(clearTabParam).toHaveBeenCalledTimes(1)
    dispose()
  })

  it('clears the query param when archive lookup fails and ignores rejections after disposal', async () => {
    let dispose!: () => void
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(() => Promise.reject(new Error('network error')))

    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => 'tab-err',
        ready: () => true,
        findTab: () => undefined,
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    await Promise.resolve()
    await Promise.resolve()
    expect(loadArchivedWorkspaceOfTab).toHaveBeenCalledExactlyOnceWith('tab-err')
    expect(revealTab).not.toHaveBeenCalled()
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()

    let rejectAfterDispose!: (err: Error) => void
    const clearAfterDispose = vi.fn()
    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => 'tab-disposed',
        ready: () => true,
        findTab: () => undefined,
        loadArchivedWorkspaceOfTab: () => new Promise<void>((_resolve, reject) => {
          rejectAfterDispose = reject
        }),
        revealTab,
        clearTabParam: clearAfterDispose,
      })
    })

    dispose()
    rejectAfterDispose(new Error('late failure'))
    await Promise.resolve()
    await Promise.resolve()
    expect(clearAfterDispose).not.toHaveBeenCalled()
  })

  it('follows a failover replacement returned by loadArchivedWorkspaceOfTab', async () => {
    let dispose!: () => void
    const replacement = makeTab('tab-new', 'ws-arch')
    const loadedTabs = new Map<string, Tab>()
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const loadArchivedWorkspaceOfTab = vi.fn(async (id: string) => {
      if (id === 'tab-old') {
        loadedTabs.set(replacement.id, replacement)
        return replacement.id
      }
      return undefined
    })

    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => 'tab-old',
        ready: () => true,
        findTab: id => loadedTabs.get(id),
        loadArchivedWorkspaceOfTab,
        revealTab,
        clearTabParam,
      })
    })

    await Promise.resolve()
    expect(loadArchivedWorkspaceOfTab).toHaveBeenCalledExactlyOnceWith('tab-old')
    expect(revealTab).toHaveBeenCalledExactlyOnceWith(replacement)
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()
  })

  it('follows a failover replacement returned by resolveTabId when not in active or archived lookup', async () => {
    let dispose!: () => void
    const successor = makeTab('tab-successor', 'ws-active')
    const loadedTabs = new Map<string, Tab>([['tab-successor', successor]])
    const revealTab = vi.fn()
    const clearTabParam = vi.fn()
    const resolveTabId = vi.fn(async (id: string) => (id === 'tab-retired' ? 'tab-successor' : undefined))

    createRoot((d) => {
      dispose = d
      useTabDeepLink({
        tabId: () => 'tab-retired',
        ready: () => true,
        findTab: id => loadedTabs.get(id),
        resolveTabId,
        revealTab,
        clearTabParam,
      })
    })

    await Promise.resolve()
    expect(resolveTabId).toHaveBeenCalledExactlyOnceWith('tab-retired')
    expect(revealTab).toHaveBeenCalledExactlyOnceWith(successor)
    expect(clearTabParam).toHaveBeenCalledOnce()
    dispose()
  })

  it('batches revealTab and clearTabParam so downstream observers see both updates atomically', () => {
    let dispose!: () => void
    let setReady!: (value: boolean) => void
    const tab2 = makeTab('tab-2', 'ws-2')
    const snapshots: Array<{ tabId: string | undefined, revealed: string | undefined }> = []

    createRoot((d) => {
      dispose = d
      const [param, setParam] = createSignal<string | undefined>('tab-2')
      const [revealed, setRevealed] = createSignal<string | undefined>(undefined)
      const [ready, _setReady] = createSignal(false)
      setReady = _setReady

      createEffect(() => {
        snapshots.push({ tabId: param(), revealed: revealed() })
      })

      useTabDeepLink({
        tabId: param,
        ready,
        findTab: candidate => (candidate === 'tab-2' ? tab2 : undefined),
        revealTab: tab => setRevealed(tab.id),
        clearTabParam: () => setParam(undefined),
      })
    })

    expect(snapshots).toEqual([{ tabId: 'tab-2', revealed: undefined }])
    setReady(true)
    expect(snapshots).toEqual([
      { tabId: 'tab-2', revealed: undefined },
      { tabId: undefined, revealed: 'tab-2' },
    ])
    dispose()
  })
})
