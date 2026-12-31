import type { AgentTab, Tab } from '~/stores/tab.types'
import { createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { registerEditorRef, unregisterEditorRef } from '~/stores/editorRef.store'
import { createSelectionDestinationResolver } from './selectionDestination'

function agent(id: string, fields: Partial<AgentTab> = {}): AgentTab {
  return {
    id,
    title: id,
    type: TabType.AGENT,
    workspaceId: 'workspace',
    workerId: 'worker',
    workingDir: '/repo',
    gitToplevel: '/repo',
    ...fields,
  }
}

const source = { workerId: 'worker', gitToplevel: '/repo', workingDir: '/repo' }
const registered = new Set<string>()

afterEach(() => {
  for (const id of registered)
    unregisterEditorRef(id)
  registered.clear()
})

function mountEditor(id: string, writable = () => true) {
  let draft = 'Existing draft'
  const focus = vi.fn()
  const insert = vi.fn()
  registerEditorRef(id, {
    get: () => draft,
    set: (text) => { draft = text },
    insert,
    writable,
    focus,
  })
  registered.add(id)
  return {
    draft: () => draft,
    insert,
    focus,
  }
}

function fixture(tabs: Tab[], visible: string[], acceptsComposerText = (_agentId: string) => true) {
  const activate = vi.fn()
  const notify = vi.fn()
  const resolve = createSelectionDestinationResolver({
    mruTabs: () => tabs,
    visibleAgentIds: () => new Set(visible),
    checkout: tab => tab.gitToplevel ?? '',
    homeDir: () => '',
    isArchived: () => false,
    acceptsComposerText,
    activate,
    notify,
  })
  return { resolve, activate, notify }
}

describe('createSelectionDestinationResolver', () => {
  it('describes and inserts into the newest visible writable agent on the source checkout', () => {
    const matching = agent('matching', { workingDir: '/repo/src' })
    const { resolve, activate } = fixture([
      agent('other-worker', { workerId: 'remote' }),
      agent('other-checkout', { gitToplevel: '/worktree' }),
      agent('hidden-match'),
      agent('read-only-child', { parentAgentId: 'parent', acceptsMessages: false }),
      matching,
      agent('older-match'),
    ], [
      'other-worker',
      'other-checkout',
      'read-only-child',
      'matching',
      'older-match',
    ])
    const editor = mountEditor(matching.id)
    const destination = resolve(source)
    expect(destination).toMatchObject({ agentId: 'matching', workerId: 'worker' })

    expect(destination?.title).toBe('matching')
    expect(destination?.formatSourcePath('src/main.ts')).toBe('main.ts')
    destination?.insert('> Selected excerpt')
    expect(editor.draft()).toBe('Existing draft\n\n> Selected excerpt')
    expect(editor.focus).toHaveBeenCalledOnce()
    expect(activate).toHaveBeenCalledWith(matching)
  })

  it('uses the source agent for a writable transcript and falls back to recency without a visible match', () => {
    const { resolve } = fixture([
      agent('newest', { workerId: 'remote' }),
      agent('source-agent'),
    ], ['newest'])

    expect(resolve({ ...source, agentId: 'source-agent' })?.title).toBe('source-agent')
    expect(resolve(source)?.title).toBe('newest')
    expect(resolve(source)?.formatSourcePath('/repo/src/main.ts')).toBe('/repo/src/main.ts')
    expect(resolve({ workerId: 'worker' })?.title).toBe('newest')
    expect(resolve()?.title).toBe('newest')
  })

  it('falls back to the newest writable agent for an inline mention', () => {
    const writable = agent('recent-other-checkout', { gitToplevel: '/other', workingDir: '/other' })
    const { resolve, activate } = fixture([
      { id: 'terminal', type: TabType.TERMINAL, workspaceId: 'workspace' },
      agent('read-only', { parentAgentId: 'parent', acceptsMessages: false }),
      writable,
      agent('hidden-match'),
    ], ['terminal', 'read-only'])
    const editor = mountEditor(writable.id)
    const destination = resolve(source)
    expect(destination?.title).toBe(writable.title)
    expect(destination?.insert(`@${destination.formatSourcePath('/repo/file.ts')}`, 'inline')).toBe(true)
    expect(editor.insert).toHaveBeenCalledExactlyOnceWith('@/repo/file.ts')
    expect(editor.focus).toHaveBeenCalledOnce()
    expect(activate).toHaveBeenCalledExactlyOnceWith(writable)
  })

  it('offers no destination when the workspace contains only non-writable tabs', () => {
    const { resolve } = fixture([
      { id: 'file', type: TabType.FILE, workspaceId: 'workspace' },
      agent('read-only', { parentAgentId: 'parent', acceptsMessages: false }),
    ], ['file', 'read-only'])
    expect(resolve(source)).toBeUndefined()
  })

  it('matches equivalent Windows checkout paths on the same Worker', () => {
    const { resolve } = fixture([
      agent('newest', { gitToplevel: 'C:\\other' }),
      agent('matching', { gitToplevel: 'C:\\Repo' }),
    ], ['newest', 'matching'])

    expect(resolve({ workerId: 'worker', gitToplevel: 'c:/repo' })?.title).toBe('matching')
  })

  it('resolves a relative file path against its source on a different Worker', () => {
    const { resolve } = fixture([
      agent('remote', { workerId: 'remote' }),
    ], ['remote'])
    expect(resolve(source)?.formatSourcePath('src/main.ts')).toBe('/repo/src/main.ts')
  })

  it('skips an agent whose composer does not accept text and refuses a stale destination', () => {
    const tabs = [
      agent('question'),
      agent('chat'),
    ]
    const blocked = new Set<string>(['question'])
    const { resolve, notify, activate } = fixture(tabs, ['question', 'chat'], id => !blocked.has(id))
    const editor = mountEditor('chat')
    const destination = resolve(source)
    expect(destination?.title).toBe('chat')

    blocked.add('chat')
    expect(destination?.insert('incoming selection')).toBe(false)
    expect(editor.draft()).toBe('Existing draft')
    expect(activate).not.toHaveBeenCalled()
    expect(notify).toHaveBeenCalledOnce()
  })

  it('skips a registered read-only composer and reports when a chosen destination closes', () => {
    const tabs = [
      agent('disabled'),
      agent('available'),
    ]
    const { resolve, activate, notify } = fixture(tabs, ['disabled', 'available'])
    mountEditor('disabled', () => false)
    const destination = resolve(source)
    expect(destination?.title).toBe('available')

    tabs.pop()
    destination?.insert('Selected excerpt')
    expect(activate).not.toHaveBeenCalled()
    expect(notify).toHaveBeenCalledWith('The composer for available no longer accepts this insertion.')
    expect(resolve(source)).toBeUndefined()
  })

  it('reactively updates resolved destination when an editor registers, flips writability, or unregisters', () => {
    const tabs = [
      agent('primary'),
      agent('fallback'),
    ]
    const { resolve } = fixture(tabs, ['primary', 'fallback'])
    const [writable, setWritable] = createSignal(false)

    createRoot((dispose) => {
      const resolved = createMemo(() => resolve(source)?.title)
      expect(resolved()).toBe('primary')

      mountEditor('primary', writable)
      expect(resolved()).toBe('fallback')

      setWritable(true)
      expect(resolved()).toBe('primary')

      setWritable(false)
      expect(resolved()).toBe('fallback')

      unregisterEditorRef('primary')
      registered.delete('primary')
      expect(resolved()).toBe('primary')

      dispose()
    })
  })
})
