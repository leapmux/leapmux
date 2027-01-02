import type { FindFilesResponse } from '~/generated/proto/leapmux/v1/file_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { FindFilesResponseSchema, FoundFileEntrySchema } from '~/generated/proto/leapmux/v1/file_pb'
import { SearchHitSchema } from '~/generated/proto/leapmux/v1/search_pb'
import { deferred } from '~/test-support/async'
import {
  CONTENT_SEARCH_DEBOUNCE_MS,
  resolveMentionCompletions,
  setCompletionMentionsProviderForTests,
  setContentSearchForTests,
  setFindFilesRpcForTests,
} from './mentionSource'

describe('mentionSource', () => {
  beforeEach(() => setContentSearchForTests(async () => []))
  afterEach(() => {
    setContentSearchForTests(undefined)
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

  it('offers a Computer tab as a tab, with its own kind, badge, and checkout folder', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'computer', id: 'cp_1', label: 'Desktop', detail: '/home/dev/billing', workerId: 'wk_1' },
      { kind: 'workspace', id: 'ws_1', label: 'Desktop work' },
    ])
    const match = { trigger: 'mention', prefix: '@', query: 'Desk', from: 0, to: 5 } as const
    for (const scope of ['tab', 'computer']) {
      const { items } = await resolveMentionCompletions({ ...match, scope }, {}, { category: 'all' })
      expect(items).toEqual([expect.objectContaining({
        label: 'Desktop',
        badge: 'Computer',
        detail: 'billing',
        iconKind: 'computer',
        category: 'tabs',
        insertText: '[Desktop](leapmux:computer/cp_1,worker=wk_1) ',
      })])
    }
    const browserOnly = await resolveMentionCompletions({ ...match, scope: 'browser' }, {}, { category: 'all' })
    expect(browserOnly.items).toEqual([])
  })

  it('finds a tab by its kind as by a second name', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'skill', id: 'compact', label: '/compact' },
      { kind: 'computer', id: 'cp_1', label: 'imac · Display 1', boost: 150 },
      { kind: 'agent', id: 'ag_1', label: 'Computer Use review' },
      { kind: 'agent', id: 'ag_2', label: 'Billing Agent' },
      { kind: 'browser', id: 'br_1', label: 'Dashboard' },
      { kind: 'workspace', id: 'ws_1', label: 'Auth' },
    ])
    const labels = async (query: string) => (await resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query, from: 0, to: query.length + 1 },
      {},
      { category: 'all' },
    )).items.map(item => item.label)
    expect(await labels('computer')).toEqual(['imac · Display 1', 'Computer Use review'])
    expect(await labels('comp')).toEqual(['imac · Display 1', 'Computer Use review', '/compact'])
    expect(await labels('Comp')).toEqual(['imac · Display 1', 'Computer Use review'])
    // An agent that also has the word in its name comes first.
    expect(await labels('agent')).toEqual(['Billing Agent', 'Computer Use review'])
    // Two letters are the start of too many words.
    expect(await labels('co')).toEqual(['Computer Use review', '/compact'])
    expect(await labels('imac')).toEqual(['imac · Display 1'])
    expect(await labels('brow')).toEqual(['Dashboard'])
    // Only tabs have this rule, and only the start of the kind counts.
    expect(await labels('workspace')).toEqual([])
    expect(await labels('uter')).toEqual(['Computer Use review'])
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

    await vi.advanceTimersByTimeAsync(CONTENT_SEARCH_DEBOUNCE_MS)
    const [r1, r2, r3] = await Promise.all([p1, p2, p3])
    expect(rpc).toHaveBeenCalledTimes(1)
    expect(rpc.mock.calls[0]![1].query).toBe('auth')
    expect(r1.items).toEqual([])
    expect(r2.items).toEqual([])
    expect(r3.items.map(i => i.label)).toEqual(['src/auth.ts'])
  })
})

describe('content matches of mentions', () => {
  type Target = Parameters<typeof create<typeof SearchHitSchema>>[1] extends infer T ? NonNullable<T> extends { target?: infer U } ? U : never : never
  const hit = (title: string, target: Target, text = `The body of ${title}`) =>
    create(SearchHitSchema, { title, snippet: [{ text: 'The  ', matched: false }, { text, matched: true }], target })
  const artifact = hit('Billing plan', { case: 'artifact', value: { artifactId: 'art', revisionId: 'r2' } })
  const memory = hit('Release rules', { case: 'memory', value: { entryId: 'mem' } })
  const role = hit('Reviewer', { case: 'memory', value: { entryId: 'role:rev', isRole: true } })
  const automation = hit('Nightly', { case: 'automation', value: { automationId: 'auto' } })
  const search = vi.fn(async (domain: string) => domain === 'artifact' ? [artifact] : domain === 'memory' ? [memory, role] : [automation])
  const target = { workerId: 'wk' }
  const resolve = (query: string, options: { scope?: string, category?: 'all' | 'memory' | 'tabs' | 'files', target?: Parameters<typeof resolveMentionCompletions>[1] } = {}) =>
    resolveMentionCompletions(
      { trigger: 'mention', prefix: '@', query, from: 0, to: query.length + 1, ...(options.scope && { scope: options.scope }) },
      options.target ?? target,
      { category: options.category ?? 'all' },
    )

  beforeEach(() => {
    search.mockClear()
    setContentSearchForTests(search)
  })
  afterEach(() => {
    vi.useRealTimers()
    setContentSearchForTests(undefined)
    setCompletionMentionsProviderForTests(undefined)
  })

  it('finds entities that the shell did not load, with an address and the text around the match', async () => {
    const { items } = await resolve('idempotent')
    expect(items.map(item => item.insertMention?.href)).toEqual(expect.arrayContaining([
      expect.stringMatching(/^leapmux:artifact\/art,.*rev=r2/),
      'leapmux:memory/mem',
      'leapmux:role/rev',
      expect.stringMatching(/^leapmux:automation\/auto,worker=wk/),
    ]))
    expect(items.find(item => item.label === 'Billing plan')).toMatchObject({ detail: 'The The body of Billing plan', badge: 'Artifact' })
  })

  it('ranks a name above a content match and shows each entity once', async () => {
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem', label: 'Release rules' },
      { kind: 'agent', id: 'a', label: 'Release agent' },
      { kind: 'artifact', id: 'art', label: 'Plan of the open tab', workerId: 'wk', params: { rev: 'r1' } },
    ])
    const { items } = await resolve('release')
    expect(items.slice(0, 2).map(item => item.label).toSorted()).toEqual(['Release agent', 'Release rules'])
    expect(items.filter(item => item.iconKind === 'memory')).toHaveLength(1)
    const open = items.filter(item => item.iconKind === 'artifact')
    expect(open).toHaveLength(1)
    expect(open[0]).toMatchObject({ label: 'Plan of the open tab', insertMention: { href: expect.stringContaining('rev=r1') } })
  })

  it.each([
    [{ scope: 'memory' }, ['memory'], ['memory']],
    [{ scope: 'role' }, ['memory'], ['role']],
    [{ scope: 'artifact' }, ['artifact'], ['artifact']],
    [{ scope: 'file' }, [], []],
    [{ category: 'memory' }, ['memory'], ['memory', 'role']],
    [{ category: 'tabs' }, ['artifact', 'automation'], ['artifact', 'automation']],
    [{ category: 'files' }, [], []],
  ] as const)('searches only what %j can show', async (options, domains, kinds) => {
    const { items } = await resolve('plan', options)
    expect(search.mock.calls.map(call => call[0])).toEqual(domains)
    expect(items.map(item => item.iconKind).toSorted()).toEqual(kinds)
  })

  it('sends no search for a short query, a sign, an offline Worker, or no Worker', async () => {
    await resolve('p')
    await resolve('--')
    await resolve('plan', { target: { workerId: 'wk', workerOnline: false } })
    await resolve('plan', { target: {} })
    expect(search).not.toHaveBeenCalled()
    await resolve('검색')
    expect(search).toHaveBeenCalled()
  })

  it('leaves out instructions and keeps the other matches when one search fails', async () => {
    setContentSearchForTests(async (domain) => {
      if (domain === 'artifact')
        throw new Error('no index')
      return domain === 'memory' ? [hit('Instructions', { case: 'memory', value: { entryId: 'instructions:user', isInstruction: true } }), memory] : []
    })
    expect((await resolve('plan')).items.map(item => item.label)).toEqual(['Release rules'])
  })

  it('waits for a pause and stops when the user types on', async () => {
    vi.useFakeTimers()
    const abort = new AbortController()
    const result = resolveMentionCompletions({ trigger: 'mention', prefix: '@', query: 'pla', from: 0, to: 4 }, target, { category: 'memory', signal: abort.signal })
    await vi.advanceTimersByTimeAsync(CONTENT_SEARCH_DEBOUNCE_MS - 1)
    abort.abort()
    await vi.advanceTimersByTimeAsync(CONTENT_SEARCH_DEBOUNCE_MS)
    await result
    expect(search).not.toHaveBeenCalled()
  })
})
