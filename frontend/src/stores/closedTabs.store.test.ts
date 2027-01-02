import type { DraftTab } from './draftTabs.store'
import type { AgentTab, ArtifactsTab, ArtifactTab, BrowserTab, FileTab, ImageTab, SideChatsTab, Tab, TerminalTab, UsageTab } from './tab.types'
import { create } from '@bufbuild/protobuf'
import { unwrap } from 'solid-js/store'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { testAttachment } from '~/test-support/attachments'
import { deserializeClosedTabs, serializeClosedTabs } from './closedTabs.persistence'
import {
  closedTabItemFromTab,
  createClosedTabStore,
  MAX_CLOSED_TABS_PER_WORKSPACE,
  orderClosedTabsForRestore,
} from './closedTabs.store'
import { createDraftTabStore } from './draftTabs.store'

function makeDraft(workspaceId: string, prompt: string, id?: string): DraftTab {
  const drafts = createDraftTabStore()
  const draft = drafts.openDraft({ workspaceId, tileId: 'tile-1', mode: 'agent' })
  drafts.edit(draft.id, { prompt })
  const snapshot = structuredClone(unwrap(drafts.get(draft.id)!))
  if (id)
    snapshot.id = id
  return snapshot
}

describe('createClosedTabStore', () => {
  it('maintains LIFO order, workspaceIds, and per-workspace isolation', () => {
    const store = createClosedTabStore()
    const e1 = store.push({
      workspaceId: 'ws-1',
      label: 'First',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't1',
          label: 'First',
          workerId: 'w1',
          workingDir: '/repo',
          shell: '/bin/zsh',
          shellStartDir: '/repo',
          title: 'First',
        },
      ],
    })!
    const e2 = store.push({
      workspaceId: 'ws-1',
      label: 'Second',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't2',
          label: 'Second',
          workerId: 'w1',
          workingDir: '/repo',
          shell: '/bin/bash',
          shellStartDir: '/repo',
          title: 'Second',
        },
      ],
    })!
    const eOther = store.push({
      workspaceId: 'ws-2',
      label: 'Other',
      items: [
        {
          kind: 'terminal',
          originalTabId: 't3',
          label: 'Other',
          workerId: 'w1',
          workingDir: '/other',
          shell: '/bin/sh',
          shellStartDir: '/other',
          title: 'Other',
        },
      ],
    })!

    expect(store.workspaceIds()).toEqual(['ws-1', 'ws-2'])
    expect(store.count('ws-1')).toBe(2)
    expect(store.hasClosedTabs('ws-1')).toBe(true)
    expect(store.peek('ws-1')?.id).toBe(e2.id)

    const popped1 = store.pop('ws-1')
    expect(popped1?.id).toBe(e2.id)
    expect(store.count('ws-1')).toBe(1)
    expect(store.count('ws-2')).toBe(1)

    const popped2 = store.pop('ws-1')
    expect(popped2?.id).toBe(e1.id)
    expect(store.hasClosedTabs('ws-1')).toBe(false)
    expect(store.workspaceIds()).toEqual(['ws-2'])
    expect(store.peek('ws-2')?.id).toBe(eOther.id)
  })

  it('caps each workspace at 20 entries on push and pushBack and retains colocated draft attachments only on surviving entries', () => {
    const store = createClosedTabStore()
    for (let i = 0; i < 25; i++) {
      const draft = makeDraft('ws-1', `Prompt ${i}`, `draft-${i}`)
      store.push({
        id: `entry-${i}`,
        workspaceId: 'ws-1',
        label: `Draft ${i}`,
        items: [
          {
            kind: 'draft',
            label: `Draft ${i}`,
            draft,
            attachments: [
              testAttachment({ id: `att-${i}` }),
            ],
          },
        ],
      })
    }

    expect(store.count('ws-1')).toBe(MAX_CLOSED_TABS_PER_WORKSPACE)
    expect(store.forWorkspace('ws-1').map(e => e.id)).toEqual(
      Array.from({ length: 20 }, (_, i) => `entry-${i + 5}`),
    )
    const survivingFirst = store.forWorkspace('ws-1')[0]!.items[0]!
    expect(survivingFirst.kind === 'draft'
      ? survivingFirst.attachments
      : undefined).toHaveLength(1)

    // Pushing back onto a full 20-entry stack evicts the oldest remaining entry (`entry-5`).
    const extraDraft = makeDraft('ws-1', 'Retry', 'draft-retry')
    store.pushBack({
      id: 'entry-retry',
      workspaceId: 'ws-1',
      closedAt: Date.now(),
      label: 'Retry',
      items: [
        {
          kind: 'draft',
          label: 'Retry',
          draft: extraDraft,
          attachments: [
            testAttachment({ id: 'att-retry' }),
          ],
        },
      ],
    })

    expect(store.count('ws-1')).toBe(MAX_CLOSED_TABS_PER_WORKSPACE)
    expect(store.forWorkspace('ws-1')[0]?.id).toBe('entry-6')
    const topItem = store.peek('ws-1')?.items[0]
    expect(store.peek('ws-1')?.id).toBe('entry-retry')
    expect(topItem?.kind === 'draft'
      ? topItem.attachments
      : undefined).toHaveLength(1)
  })

  it('removes a middle entry by ID and restores an entry to top via pushBack', () => {
    const store = createClosedTabStore()
    for (const id of ['e1', 'e2', 'e3']) {
      store.push({
        id,
        workspaceId: 'ws-1',
        label: id,
        items: [
          {
            kind: 'terminal',
            originalTabId: id,
            label: id,
            workerId: 'w1',
            workingDir: '/r',
            shell: '',
            shellStartDir: '',
            title: id,
          },
        ],
      })
    }

    const removed = store.removeById('ws-1', 'e2')
    expect(removed?.id).toBe('e2')
    expect(store.forWorkspace('ws-1').map(e => e.id)).toEqual(['e1', 'e3'])

    store.pushBack(removed!)
    expect(store.forWorkspace('ws-1').map(e => e.id)).toEqual(['e1', 'e3', 'e2'])
    expect(store.peek('ws-1')?.id).toBe('e2')
  })

  it('clears a single workspace or the whole account while releasing attachments and incrementing generation', () => {
    const store = createClosedTabStore()
    const d1 = makeDraft('ws-1', 'One', 'd1')
    const d2 = makeDraft('ws-2', 'Two', 'd2')
    store.push({
      id: 'e1',
      workspaceId: 'ws-1',
      label: 'One',
      items: [
        {
          kind: 'draft',
          label: 'One',
          draft: d1,
          attachments: [
            testAttachment({ id: 'a1' }),
          ],
        },
      ],
    })
    store.push({
      id: 'e2',
      workspaceId: 'ws-2',
      label: 'Two',
      items: [
        {
          kind: 'draft',
          label: 'Two',
          draft: d2,
          attachments: [
            testAttachment({ id: 'a2' }),
          ],
        },
      ],
    })

    const initialGen = store.generation()
    store.deleteWorkspace('ws-1')
    expect(store.hasClosedTabs('ws-1')).toBe(false)
    expect(store.hasClosedTabs('ws-2')).toBe(true)
    const ws2Item = store.peek('ws-2')?.items[0]
    expect(ws2Item?.kind === 'draft'
      ? ws2Item.attachments
      : undefined).toHaveLength(1)

    store.clearAccount()
    expect(store.workspaceIds()).toEqual([])
    expect(store.generation()).toBe(initialGen + 1)
  })
})

describe('orderClosedTabsForRestore', () => {
  function termTab(id: string, parentTabId?: string): TerminalTab {
    return {
      type: TabType.TERMINAL,
      id,
      workspaceId: 'ws-1',
      ...(parentTabId
        ? { parentTabId }
        : {}),
    }
  }

  it('orders parents before children for 2-level, 3-level, and cyclic graphs', () => {
    const parent = termTab('parent')
    const child = termTab('child', 'parent')
    expect(orderClosedTabsForRestore([child, parent]).map(t => t.id)).toEqual(['parent', 'child'])

    const root = termTab('root')
    const mid = termTab('mid', 'root')
    const grand = termTab('grand', 'mid')
    expect(orderClosedTabsForRestore([grand, mid, root]).map(t => t.id)).toEqual(['root', 'mid', 'grand'])

    const cycA = termTab('cyc-a', 'cyc-b')
    const cycB = termTab('cyc-b', 'cyc-a')
    const cycResult = orderClosedTabsForRestore([cycA, cycB])
    expect(cycResult).toHaveLength(2)
    expect(new Set(cycResult.map(t => t.id))).toEqual(new Set(['cyc-a', 'cyc-b']))
  })
})

describe('closedTabItemFromTab', () => {
  it('converts agent tabs with resumeHandle precedence, scratch flag, options, and additionalDirs', () => {
    const baseAgent: AgentTab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'Feature Agent',
      optionValues: { model: 'claude-opus-4-6' },
      additionalDirs: ['/extra'],
      roleId: 'on-call',
      withoutWorkspaceMemory: true,
      scratchId: 'scr-1',
      tileId: 'tile-1',
    }

    const withBoth = closedTabItemFromTab({ ...baseAgent, resumeHandle: 'handle-1', agentSessionId: 'sess-1' })
    expect(withBoth).toEqual({
      kind: 'agent',
      originalTabId: 'a1',
      label: 'Feature Agent',
      workerId: 'w1',
      workingDir: '/repo',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'Feature Agent',
      resumeSessionId: 'handle-1',
      options: { model: 'claude-opus-4-6' },
      additionalDirs: ['/extra'],
      roleId: 'on-call',
      withoutWorkspaceMemory: true,
      scratch: true,
      tileId: 'tile-1',
    })

    const sessionOnly = closedTabItemFromTab({ ...baseAgent, agentSessionId: 'sess-1' })
    expect(sessionOnly?.kind === 'agent' && sessionOnly.resumeSessionId).toBe('sess-1')

    const sessionless = closedTabItemFromTab(baseAgent)
    expect(sessionless?.kind === 'agent' && 'resumeSessionId' in sessionless).toBe(false)
  })

  it('rejects agents with AgentProvider.UNSPECIFIED', () => {
    const bad: AgentTab = {
      type: TabType.AGENT,
      id: 'a-unspecified',
      workspaceId: 'ws-1',
      workerId: 'w1',
      agentProvider: AgentProvider.UNSPECIFIED,
    }
    expect(closedTabItemFromTab(bad)).toBeUndefined()
  })

  it('converts subagent tabs using rootAgentId or nativeRootAgentId and omits tileId', () => {
    const sub: AgentTab = {
      type: TabType.AGENT,
      id: 'sub-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'Explorer',
      parentAgentId: 'root-1',
      nativeRootAgentId: 'root-1',
      tileId: 'tile-1',
    }
    const item = closedTabItemFromTab(sub)
    expect(item).toEqual({
      kind: 'subagent',
      originalTabId: 'sub-1',
      label: 'Explorer',
      childAgentId: 'sub-1',
      parentAgentId: 'root-1',
      rootAgentId: 'root-1',
      title: 'Explorer',
    })
    expect(item && 'tileId' in item).toBe(false)
  })

  it('rejects offline browsers and normalizes online browser url and networkWorkerId', () => {
    const offline: BrowserTab = {
      type: TabType.BROWSER,
      id: 'b-off',
      workspaceId: 'ws-1',
      workerId: 'w1',
      url: 'about:blank',
      offline: true,
    }
    expect(closedTabItemFromTab(offline)).toBeUndefined()

    const onlineSameNetwork: BrowserTab = {
      type: TabType.BROWSER,
      id: 'b-on',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      url: '',
      networkWorkerId: 'w1',
      tileId: 'tile-1',
    }
    expect(closedTabItemFromTab(onlineSameNetwork)).toEqual({
      kind: 'browser',
      originalTabId: 'b-on',
      label: 'Browser',
      workerId: 'w1',
      workingDir: '/repo',
      url: 'about:blank',
      networkWorkerId: '',
      tileId: 'tile-1',
    })

    const routed = closedTabItemFromTab({ ...onlineSameNetwork, url: 'https://example.com', networkWorkerId: 'w2' })
    expect(routed?.kind === 'browser' && routed.networkWorkerId).toBe('w2')
  })

  it('converts image tabs with positive int64 imageSeq and rejects invalid seq or index', () => {
    const valid: ImageTab = {
      type: TabType.IMAGE,
      id: 'img-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'shot.png',
      imageAgentId: 'a1',
      imageSeq: 42n,
      imageIndex: 0,
    }
    expect(closedTabItemFromTab(valid)).toEqual({
      kind: 'image',
      originalTabId: 'img-1',
      label: 'shot.png',
      workerId: 'w1',
      title: 'shot.png',
      imageAgentId: 'a1',
      imageSeq: '42',
      imageIndex: 0,
    })

    expect(closedTabItemFromTab({ ...valid, imageSeq: 0n })).toBeUndefined()
    expect(closedTabItemFromTab({ ...valid, imageSeq: -1n })).toBeUndefined()
    expect(closedTabItemFromTab({ ...valid, imageIndex: -1 })).toBeUndefined()
  })

  it('converts artifact and artifacts library tabs and rejects missing artifact identifiers', () => {
    const artifact: ArtifactTab = {
      type: TabType.ARTIFACT,
      id: 'art-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'Plan',
      artifactAddress: create(ArtifactAddressSchema, {
        ref: { artifactId: 'aid-1', revisionId: 'rev-1' },
        source: {
          reference: { case: 'tabId', value: 'art-1' },
        },
      }),
      tileId: 'tile-1',
    }
    const item = closedTabItemFromTab(artifact, { artifactViewMode: 'source' })
    expect(item).toEqual({
      kind: 'artifact',
      originalTabId: 'art-1',
      label: 'Plan',
      workerId: 'w1',
      artifactId: 'aid-1',
      revisionId: 'rev-1',
      artifactViewMode: 'source',
      tileId: 'tile-1',
    })
    expect(item && 'sourceTabId' in item).toBe(false)
    expect(closedTabItemFromTab({ ...artifact, artifactAddress: undefined })).toBeUndefined()

    const library: ArtifactsTab = {
      type: TabType.ARTIFACTS,
      id: 'lib-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      tileId: 'tile-2',
    }
    expect(closedTabItemFromTab(library)).toEqual({
      kind: 'artifacts',
      originalTabId: 'lib-1',
      label: 'Artifacts Library',
      workerId: 'w1',
      workingDir: '/repo',
      tileId: 'tile-2',
    })
  })

  it('converts terminal and file tabs while normalizing empty parentTabId and validating displayMode', () => {
    const term: TerminalTab = {
      type: TabType.TERMINAL,
      id: 'term-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      shell: '/bin/zsh',
      shellStartDir: '/repo/sub',
      title: 'Build',
      parentTabId: '',
      tileId: 'tile-1',
    }
    const termItem = closedTabItemFromTab(term)
    expect(termItem).toEqual({
      kind: 'terminal',
      originalTabId: 'term-1',
      label: 'Build',
      workerId: 'w1',
      workingDir: '/repo',
      shell: '/bin/zsh',
      shellStartDir: '/repo/sub',
      title: 'Build',
      tileId: 'tile-1',
    })
    expect(termItem && 'parentTabId' in termItem).toBe(false)

    const file: FileTab = {
      type: TabType.FILE,
      id: 'file-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo',
      filePath: '/repo/README.md',
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-working',
      displayMode: 'split',
      fileOpenSource: 'changed',
      fileBaseRef: 'refs/heads/release/1.4',
    }
    expect(closedTabItemFromTab(file)).toEqual({
      kind: 'file',
      originalTabId: 'file-1',
      label: 'README.md',
      workerId: 'w1',
      workingDir: '/repo',
      filePath: '/repo/README.md',
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-working',
      displayMode: 'split',
      fileOpenSource: 'changed',
      fileBaseRef: 'refs/heads/release/1.4',
    })
    const withoutBase = closedTabItemFromTab({ ...file, fileBaseRef: undefined })
    expect(withoutBase?.kind === 'file' && 'fileBaseRef' in withoutBase).toBe(false)

    const badDisplayMode = closedTabItemFromTab({ ...file, displayMode: 'invalid-mode' })
    expect(badDisplayMode?.kind === 'file' && 'displayMode' in badDisplayMode).toBe(false)
    expect(closedTabItemFromTab({ ...file, filePath: '' })).toBeUndefined()
    expect(closedTabItemFromTab({ ...file, workerId: '' } as Tab)).toBeUndefined()
  })

  it('persists and restores closed usage tabs across reload', () => {
    const usageTab: UsageTab = {
      type: TabType.USAGE,
      id: 'usage-1',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-usage',
    }
    const item = closedTabItemFromTab(usageTab)
    expect(item).toEqual({
      kind: 'usage',
      originalTabId: 'usage-1',
      label: 'Usage',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-usage',
    })

    const store = createClosedTabStore()
    store.push({
      id: 'entry-usage',
      workspaceId: 'ws-1',
      closedAt: 1700000000000,
      label: 'Usage',
      items: [item!],
    })
    const serialized = serializeClosedTabs(store)
    const restored = deserializeClosedTabs(serialized)
    expect(restored['ws-1']).toHaveLength(1)
    expect(restored['ws-1']?.[0]?.items).toEqual([item])
  })

  it('restores utility tabs without saving queries or editor content', () => {
    const base = { workspaceId: 'ws-1', workerId: 'w-1', tileId: 'tile' }
    const items = [
      closedTabItemFromTab({ ...base, id: 'a', type: TabType.AUTOMATION, automationId: 'job' })!,
      closedTabItemFromTab({ ...base, id: 'b', type: TabType.PREVIOUS_ATTEMPT, attemptAgentId: 'old' })!,
      closedTabItemFromTab({ ...base, id: 'c', type: TabType.SEARCH })!,
      closedTabItemFromTab({ ...base, id: 'd', type: TabType.OVERVIEW })!,
      closedTabItemFromTab({ ...base, id: 'e', type: TabType.MEMORY })!,
    ]
    const store = createClosedTabStore()
    store.push({ id: 'closed', workspaceId: 'ws-1', closedAt: 100, label: 'Views', items })
    const restored = deserializeClosedTabs(serializeClosedTabs(store))
    expect(restored['ws-1']?.[0]?.items).toEqual(items)
    expect(items[0]).toMatchObject({ kind: 'automation', targetId: 'job' })
    expect(items[1]).toMatchObject({ kind: 'previousAttempt', targetId: 'old' })
    expect(closedTabItemFromTab({ ...base, id: 'f', type: TabType.PREVIOUS_ATTEMPT })).toBeUndefined()
  })

  it('persists and restores closed Side Chats tabs across reload', () => {
    const sideChatsTab: SideChatsTab = {
      type: TabType.SIDE_CHATS,
      id: 'side-chats-1',
      workspaceId: 'ws-1',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-side-chats',
    }
    const item = closedTabItemFromTab(sideChatsTab)
    expect(item).toEqual({
      kind: 'sideChats',
      originalTabId: 'side-chats-1',
      label: 'Side Chats',
      workerId: 'w-1',
      workingDir: '/repo',
      tileId: 'tile-side-chats',
    })

    const store = createClosedTabStore()
    store.push({
      id: 'entry-side-chats',
      workspaceId: 'ws-1',
      closedAt: 1700000000000,
      label: 'Side Chats',
      items: [item!],
    })
    const serialized = serializeClosedTabs(store)
    const restored = deserializeClosedTabs(serialized)
    expect(restored['ws-1']).toHaveLength(1)
    expect(restored['ws-1']?.[0]?.items).toEqual([item])
  })
})
