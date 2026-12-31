import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import {
  ArtifactHitTargetSchema,
  CodeHitTargetSchema,
  MemoryHitTargetSchema,
  SearchDomain,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchTextSegmentSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { setStorageAccountForTests, storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import {
  buildArtifactSearchQuery,
  buildCodeHitOpenPlan,
  createPendingSearchJumps,
  extractHighlightQuery,
  memoryTargetFromSearchHit,
} from './searchHitTargets'

describe('searchHitTargets', () => {
  it('strips query filters when deriving in-pane highlight text', () => {
    expect(extractHighlightQuery('designSpecAlphaV1 versions:all')).toBe('designSpecAlphaV1')
    expect(extractHighlightQuery('type:code lang:go retryDelay')).toBe('retryDelay')
    expect(extractHighlightQuery('"exact quoted phrase"')).toBe('exact quoted phrase')
    expect(extractHighlightQuery('연결 retryDelayHorizon')).toBe('retryDelayHorizon')
    expect(extractHighlightQuery('   ')).toBe('')

    // Tier 3 Korean 조사 / Chinese SC<->TC hits forward the actual matched snippet root into literal in-pane Find.
    const koHit = create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: 'chat:ko-1',
      snippet: [
        create(SearchTextSegmentSchema, { text: '여기에 ', matched: false }),
        create(SearchTextSegmentSchema, { text: '데이터베이스', matched: true }),
        create(SearchTextSegmentSchema, { text: '를 연결했습니다', matched: false }),
      ],
    })
    expect(extractHighlightQuery('데이터베이스에서', koHit)).toBe('데이터베이스')

    const zhHit = create(SearchHitSchema, {
      domain: SearchDomain.CHAT,
      hitId: 'chat:zh-1',
      snippet: [
        create(SearchTextSegmentSchema, { text: '系統', matched: true }),
        create(SearchTextSegmentSchema, { text: '設定已完成', matched: false }),
      ],
    })
    expect(extractHighlightQuery('系统', zhHit)).toBe('系統')
  })

  it('places line fragment in the 4th handleFileOpen target argument and builds a >1 MiB searchWindowRequest', () => {
    const hit = create(SearchHitSchema, {
      domain: SearchDomain.CODE,
      hitId: 'code:w1:/repo/big.log:45400',
      workerId: 'w1',
      locator: create(SearchSourceLocatorSchema, {
        line: 45400,
        startByte: 1_500_000n,
        endByte: 1_500_012n,
      }),
      target: {
        case: 'code',
        value: create(CodeHitTargetSchema, {
          absPath: '/repo/big.log',
          rootPath: '/repo',
          relPath: 'big.log',
        }),
      },
    })

    const plan = buildCodeHitOpenPlan(hit, 'type:code retryDelay', 7)
    expect(plan).toEqual({
      path: '/repo/big.log',
      at: { workerId: 'w1', workingDir: '/repo' },
      target: { lineRange: { startLine: 45400, endLine: 45400 }, fragment: 'L45400' },
      windowRequest: {
        workerId: 'w1',
        filePath: '/repo/big.log',
        aroundByteOffset: 1_500_000,
        matchEndByteOffset: 1_500_012,
        targetLine: 45400,
        query: 'retryDelay',
        nonce: 7,
      },
    })
    expect('fragment' in plan!.at).toBe(false)
  })

  it('builds ArtifactTabView searchQuery for single-artifact hits and omits group hits', () => {
    const artHit = create(SearchHitSchema, {
      domain: SearchDomain.ARTIFACT,
      hitId: 'art:a1:rev-1',
      workerId: 'w1',
      target: {
        case: 'artifact',
        value: create(ArtifactHitTargetSchema, {
          artifactId: 'a1',
          revisionId: 'rev-1',
        }),
      },
    })
    expect(buildArtifactSearchQuery(artHit, 'designSpecAlphaV1 versions:all', 4)).toEqual({
      workerId: 'w1',
      artifactId: 'a1',
      revisionId: 'rev-1',
      query: 'designSpecAlphaV1',
      nonce: 4,
    })

    const groupHit = create(SearchHitSchema, {
      domain: SearchDomain.ARTIFACT,
      hitId: 'art:group:g1',
      workerId: 'w1',
      target: {
        case: 'artifact',
        value: create(ArtifactHitTargetSchema, {
          groupId: 'g1',
          isGroup: true,
        }),
      },
    })
    expect(buildArtifactSearchQuery(groupHit, 'needle', 5)).toBeUndefined()
  })

  it('clears pending search jumps on consumption, account end, and storage account switch', () => {
    const accountEndListeners = new Set<() => void>()
    const onAccountEnd = (listener: () => void) => {
      accountEndListeners.add(listener)
      return () => {
        accountEndListeners.delete(listener)
      }
    }

    createRoot((dispose) => {
      const jumps = createPendingSearchJumps({ onAccountEnd })

      const fileNonce = jumps.fileSearchWindow.nextNonce()
      jumps.fileSearchWindow.set({
        workerId: 'w1',
        filePath: '/repo/a.ts',
        aroundByteOffset: 100,
        targetLine: 10,
        query: 'needle',
        nonce: fileNonce,
      })
      jumps.fileSearchWindow.onConsumed(fileNonce + 99)
      expect(jumps.fileSearchWindow.active()?.nonce).toBe(fileNonce)
      jumps.fileSearchWindow.onConsumed(fileNonce)
      expect(jumps.fileSearchWindow.active()).toBeUndefined()

      const artNonce = jumps.artifactSearchQuery.nextNonce()
      jumps.artifactSearchQuery.set({
        workerId: 'w1',
        artifactId: 'a1',
        revisionId: 'r1',
        query: 'needle',
        nonce: artNonce,
      })
      jumps.artifactSearchQuery.onConsumed(artNonce + 99)
      expect(jumps.artifactSearchQuery.active()?.nonce).toBe(artNonce)
      jumps.artifactSearchQuery.onConsumed(artNonce)
      expect(jumps.artifactSearchQuery.active()).toBeUndefined()

      // Account end clears both pending jumps.
      jumps.fileSearchWindow.set({
        workerId: 'w1',
        filePath: '/repo/a.ts',
        aroundByteOffset: 100,
        targetLine: 10,
        query: 'secret-1',
        nonce: jumps.fileSearchWindow.nextNonce(),
      })
      jumps.artifactSearchQuery.set({
        workerId: 'w1',
        artifactId: 'a1',
        query: 'secret-2',
        nonce: jumps.artifactSearchQuery.nextNonce(),
      })
      for (const fn of accountEndListeners)
        fn()
      expect(jumps.fileSearchWindow.active()).toBeUndefined()
      expect(jumps.artifactSearchQuery.active()).toBeUndefined()

      // Storage account switch also clears both pending jumps.
      jumps.fileSearchWindow.set({
        workerId: 'w1',
        filePath: '/repo/b.ts',
        aroundByteOffset: 200,
        targetLine: 20,
        query: 'secret-3',
        nonce: jumps.fileSearchWindow.nextNonce(),
      })
      jumps.artifactSearchQuery.set({
        workerId: 'w1',
        artifactId: 'a2',
        query: 'secret-4',
        nonce: jumps.artifactSearchQuery.nextNonce(),
      })
      setStorageAccountForTests(storageAccountFor(TEST_HUB, 'user-other'))
      expect(jumps.fileSearchWindow.active()).toBeUndefined()
      expect(jumps.artifactSearchQuery.active()).toBeUndefined()

      dispose()
    })
  })

  it('maps MemoryHitTarget levels and entryId into MemoryTarget for openMemory', () => {
    expect(memoryTargetFromSearchHit(create(MemoryHitTargetSchema, {
      entryId: 'e1',
      level: 'user',
    }))).toEqual({ level: 'user:', entryId: 'e1' })

    expect(memoryTargetFromSearchHit(create(MemoryHitTargetSchema, {
      entryId: 'e2',
      level: 'repository:github.com/acme/app',
    }))).toEqual({ level: 'repository:github.com/acme/app', entryId: 'e2' })

    expect(memoryTargetFromSearchHit(create(MemoryHitTargetSchema, {
      entryId: 'e3',
      level: 'workspace:ws-42',
    }))).toEqual({ level: 'workspace:ws-42', entryId: 'e3' })

    expect(memoryTargetFromSearchHit(create(MemoryHitTargetSchema, {
      entryId: 'instructions:workspace:ws-42',
      level: 'workspace:ws-42',
      isInstruction: true,
    }))).toEqual({ level: 'workspace:ws-42' })

    expect(memoryTargetFromSearchHit(create(MemoryHitTargetSchema, {
      entryId: 'role:r-9',
      level: 'role:Reviewer',
      isRole: true,
    }))).toEqual({ level: 'role:r-9' })
  })
})
