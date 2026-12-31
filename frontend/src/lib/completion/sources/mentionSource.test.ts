import type { FindFilesResponse } from '~/generated/proto/leapmux/v1/file_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { FindFilesResponseSchema, FoundFileEntrySchema } from '~/generated/proto/leapmux/v1/file_pb'
import { deferred } from '~/test-support/async'
import {
  resolveMentionCompletions,
  setCompletionMentionsProviderForTests,
  setFindFilesRpcForTests,
} from './mentionSource'

describe('mentionSource', () => {
  afterEach(() => {
    vi.useRealTimers()
    setCompletionMentionsProviderForTests(undefined)
    setFindFilesRpcForTests(undefined)
  })

  it('shortens checkout paths only for display and preserves the searchable path and address', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'agent', id: 'agent1', label: 'Reviewer', detail: '/tmp/leapmux-e2e-abc/repo' },
      { kind: 'branch', id: 'main', label: 'main', detail: 'C:\\Users\\dev\\billing', params: { dir: 'C:\\Users\\dev\\billing' } },
      { kind: 'memory', id: 'note', label: 'Location', detail: '/var/tmp/data' },
    ])
    const match = { trigger: 'mention', prefix: '@', query: '', from: 0, to: 1 } as const
    const { items } = await resolveMentionCompletions(match, {}, { category: 'all' })
    expect(items.find(i => i.label === 'Reviewer')?.detail).toBe('repo')
    const branch = items.find(i => i.label === 'main')
    expect(branch?.detail).toBe('billing')
    expect(branch?.insertMention?.href).toContain('dir=C:/Users/dev/billing')
    expect(items.find(i => i.label === 'Location')?.detail).toBe('/var/tmp/data')
    const found = await resolveMentionCompletions({ ...match, query: 'leapmux-e2e' }, {}, { category: 'all' })
    expect(found.items.map(i => i.label)).toEqual(['Reviewer'])
  })

  it('merges local entities with FindFiles results, honors @scope: filters, and keeps local mentions usable when offline', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'agent', id: 'ag_1', label: 'Auth Agent', workerId: 'wk_1' },
      { kind: 'memory', id: 'mem_1', label: 'Release Rules' },
    ])
    const rpc = vi.fn(async () => create(FindFilesResponseSchema, {
      entries: [
        create(FoundFileEntrySchema, { path: 'src/auth.ts', isDir: false, score: 100, matchIndices: [4, 5, 6, 7], isChanged: true }),
      ],
      totalIndexed: 10,
      truncated: false,
      usedGitIndex: true,
    }))
    setFindFilesRpcForTests(rpc)

    const allRes = await resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'auth', from: 0, to: 5 },
      { workerId: 'wk_1', workingDir: '/repo' },
      { category: 'all' },
    )
    expect(allRes.items.map(i => i.label)).toEqual(['Auth Agent', 'src/auth.ts'])
    const fileItem = allRes.items.find(i => i.label === 'src/auth.ts')
    expect(fileItem?.insertMention?.href).toBe('leapmux:file/src/auth.ts')

    // Command-args mode emits bare paths instead of Markdown links.
    const cmdArgsRes = await resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'auth', from: 8, to: 13, scope: 'file', inCommandArgs: true },
      { workerId: 'wk_1', workingDir: '/repo' },
      { category: 'all' },
    )
    expect(cmdArgsRes.items).toHaveLength(1)
    expect(cmdArgsRes.items[0]!.insertText).toBe('src/auth.ts ')
    expect(cmdArgsRes.items[0]!.insertMention).toBeUndefined()

    // Offline Worker keeps local tabs/memory usable and reports offline status.
    const offlineRes = await resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'rel', from: 0, to: 4 },
      { workerId: 'wk_1', workingDir: '/repo', workerOnline: false, workerName: 'dev-box' },
      { category: 'all' },
    )
    expect(offlineRes.items.map(i => i.label)).toEqual(['Release Rules'])
    expect(offlineRes.statusNote).toBe('dev-box is offline')
  })

  it('preserves the selected directory in links, menu identities and command arguments', async () => {
    setFindFilesRpcForTests(async () => create(FindFilesResponseSchema, {
      entries: [0, 1].map(rootIndex => create(FoundFileEntrySchema, { path: 'README.md', rootIndex })),
    }))
    const target = { workerId: 'wk', workingDir: '/app', additionalDirs: ['/lib'] }
    const token = { trigger: 'mention', scope: 'file', prefix: '@', query: '', from: 0, to: 6 } as const
    const { items } = await resolveMentionCompletions(token, target, { category: 'all' })
    expect.soft(new Set(items.map(item => item.id)).size).toBe(2)
    expect.soft(items[1]?.insertMention?.href).toContain('dir=/lib')
    expect.soft(items[1]?.insertMention?.id).toBe('README.md')
    const args = await resolveMentionCompletions({ ...token, inCommandArgs: true }, target, { category: 'all' })
    expect(args.items.map(item => item.insertText)).toEqual(['README.md ', '/lib/README.md '])
  })

  it('omits an unrepresentable candidate without losing adjacent mentions', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'branch', id: 'main', label: 'main', params: { dir: 'C:\\repo' } },
      { kind: 'file', id: '界'.repeat(100), label: 'long' },
      { kind: 'role', id: 'dev', label: 'developer' },
    ])
    const res = await resolveMentionCompletions({ trigger: 'mention', prefix: '@', from: 0, to: 1, query: '' }, {}, { category: 'all' })
    expect(res.items.map(i => i.label)).toEqual(['developer', 'main'])
    expect(res.items[1]?.insertMention?.href).toContain('dir=C:/repo')
  })

  it.each(['success', 'failure'])('keeps local mentions available during a remote lookup and after %s', async (outcome) => {
    setCompletionMentionsProviderForTests(() => [{ kind: 'role', id: 'dev', label: 'Developer' }])
    const response = deferred<FindFilesResponse>()
    const rpc = vi.fn(() => response.promise)
    setFindFilesRpcForTests(rpc)
    const publishPartial = vi.fn()
    const result = resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', from: 0, to: 1, query: '' },
      { workerId: 'w', workingDir: '/src', workerName: 'Builder' },
      { category: 'all', publishPartial },
    )
    expect(rpc).toHaveBeenCalledOnce()
    expect(publishPartial).toHaveBeenCalledWith(expect.objectContaining({ items: [expect.objectContaining({ label: 'Developer' })] }))

    if (outcome === 'failure') {
      response.reject(new Error('connection lost'))
      const final = await result
      expect(final.items.map(item => item.label)).toEqual(['Developer'])
      expect(final.statusNote).toBe('Builder is offline')
      return
    }
    response.resolve(create(FindFilesResponseSchema, {
      entries: [create(FoundFileEntrySchema, { path: 'build.sh', score: 10 })],
    }))
    const final = await result
    expect(final.items.map(item => item.label)).toEqual(['build.sh', 'Developer'])
    expect(final.statusNote).toBeUndefined()
  })

  it('debounces rapid FindFiles queries so aborted keystrokes coalesce into a single RPC', async () => {
    vi.useFakeTimers()
    const rpc = vi.fn(async (_workerId: string, req: { query: string }) => create(FindFilesResponseSchema, {
      entries: [
        create(FoundFileEntrySchema, { path: `src/${req.query}.ts`, isDir: false, score: 100, matchIndices: [], isChanged: false }),
      ],
      totalIndexed: 1,
      truncated: false,
      usedGitIndex: true,
    }))
    setFindFilesRpcForTests(rpc)

    const target = { workerId: 'wk_1', workingDir: '/repo' }
    const a1 = new AbortController()
    const a2 = new AbortController()
    const a3 = new AbortController()

    const p1 = resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'a', from: 0, to: 2 },
      target,
      { category: 'all', signal: a1.signal },
    )
    await vi.advanceTimersByTimeAsync(30)
    a1.abort()

    const p2 = resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'au', from: 0, to: 3 },
      target,
      { category: 'all', signal: a2.signal },
    )
    await vi.advanceTimersByTimeAsync(30)
    a2.abort()

    const p3 = resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query: 'auth', from: 0, to: 5 },
      target,
      { category: 'all', signal: a3.signal },
    )

    // No FindFiles RPC should have fired before the debounce window elapses.
    expect(rpc).toHaveBeenCalledTimes(0)

    await vi.advanceTimersByTimeAsync(120)
    const [r1, r2, r3] = await Promise.all([p1, p2, p3])
    expect(rpc).toHaveBeenCalledTimes(1)
    expect(rpc.mock.calls[0]![1].query).toBe('auth')
    expect(r1.items).toEqual([])
    expect(r2.items).toEqual([])
    expect(r3.items.map(i => i.label)).toEqual(['src/auth.ts'])
  })
})
