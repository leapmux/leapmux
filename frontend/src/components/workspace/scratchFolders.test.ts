import type { Tab } from '~/stores/tab.types'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { deferred, settle } from '~/test-support/async'
import { reviewScratchFolders, scratchFoldersOf } from './scratchFolders'

const FOLDER = '/data/scratch/s1'

function tab(id: string, over: Partial<Record<string, unknown>> = {}): Tab {
  return { type: TabType.AGENT, id, workspaceId: 'ws-1', tileId: 't', position: id, workerId: 'w1', workingDir: FOLDER, scratchId: 's1', ...over } as Tab
}

describe('scratchFoldersOf', () => {
  it('lists each folder once, for agents and terminals', () => {
    expect(scratchFoldersOf('ws-1', [
      tab('a'),
      tab('t', { type: TabType.TERMINAL }),
      tab('b', { scratchId: 's2', workingDir: '/data/scratch/s2' }),
      tab('c', { workerId: 'w2' }),
      tab('plain', { scratchId: '', workingDir: '/repo' }),
      tab('other', { workspaceId: 'ws-2', scratchId: 's3', workingDir: '/data/scratch/s3' }),
    ])).toEqual([
      { workerId: 'w1', scratchId: 's1', path: FOLDER },
      { workerId: 'w1', scratchId: 's2', path: '/data/scratch/s2' },
      { workerId: 'w2', scratchId: 's1', path: FOLDER },
    ])
  })

  it('leaves out a folder that a tab of another workspace uses, also a tab without the scratch ID', () => {
    const other = tab('x', { workspaceId: 'ws-2', scratchId: '', type: TabType.TERMINAL })
    expect(scratchFoldersOf('ws-1', [tab('a'), other])).toEqual([])
    // The same path on another Worker is another folder.
    expect(scratchFoldersOf('ws-1', [tab('a'), { ...other, workerId: 'w2' } as Tab])).toHaveLength(1)
  })

  it('leaves out a folder whose path is not known yet', () => {
    expect(scratchFoldersOf('ws-1', [tab('a', { workingDir: '' }), tab('b', { workerId: undefined })])).toEqual([])
  })
})

describe('reviewScratchFolders', () => {
  const everything = { workspaceId: 'ws-1', isOnline: () => true, isHydrated: () => true }

  it('waits for the tabs of an archived workspace', async () => {
    const [tabs, setTabs] = createSignal<Tab[]>([])
    const loaded = deferred<void>()
    const review = reviewScratchFolders({ ...everything, tabs, loadTabs: () => loaded.promise })
    expect(review.checking()).toBe(true)
    setTabs([tab('a')])
    loaded.resolve()
    await settle()
    expect(review.checking()).toBe(false)
    expect(review.folders()).toEqual([{ workerId: 'w1', scratchId: 's1', path: FOLDER }])
  })

  it('does not wait for ever when the tabs do not load', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const review = reviewScratchFolders({ ...everything, tabs: () => [], loadTabs: () => Promise.reject(new Error('offline')) })
    await settle()
    expect(review.checking()).toBe(false)
    expect(review.folders()).toEqual([])
    vi.restoreAllMocks()
  })

  it('leaves out the folder of an offline Worker, and waits for no answer from it', () => {
    const [online, setOnline] = createSignal(false)
    const review = reviewScratchFolders({
      ...everything,
      tabs: () => [tab('a'), tab('b', { workerId: 'w2', scratchId: 's2', workingDir: '/data/scratch/s2' })],
      isOnline: workerId => workerId === 'w1' || online(),
      isHydrated: id => id === 'a',
    })
    expect(review.folders().map(folder => folder.workerId)).toEqual(['w1'])
    expect(review.checking()).toBe(false)
    setOnline(true)
    expect(review.folders().map(folder => folder.workerId)).toEqual(['w1', 'w2'])
    expect(review.checking(), 'the Worker did not tell the folder of the tab yet').toBe(true)
  })

  it('waits only for the agents and terminals of this workspace', () => {
    const review = reviewScratchFolders({
      ...everything,
      tabs: () => [tab('f', { type: TabType.FILE, scratchId: undefined }), tab('x', { workspaceId: 'ws-2' })],
      isHydrated: () => false,
    })
    expect(review.checking()).toBe(false)
  })
})
