import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { FindFilesResponseSchema, FoundFileEntrySchema } from '~/generated/proto/leapmux/v1/file_pb'
import {
  resolveMentionCompletions,
  setCompletionMentionsProviderForTests,
  setFindFilesRpcForTests,
} from './mentionSource'

describe('mentionSource', () => {
  afterEach(() => {
    setCompletionMentionsProviderForTests(undefined)
    setFindFilesRpcForTests(undefined)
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
})
