import type { HubUserId } from '~/lib/browserStorage'
import type { LayoutState } from '~/lib/layout'
/// <reference types="vitest/globals" />
import { create } from '@bufbuild/protobuf'
import { batch, createEffect, createRoot, createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentGoalSnapshotSchema, AgentInfoSchema, AgentProvider, AgentStartupPromptSchema, AgentStatus, AvailableOptionGroupSchema, BackgroundTaskStatus, PermissionPresetKind, PermissionPresetSchema, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema, ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalProgress_State, TerminalProgressSchema, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { AgentStateLevelSchema, ArtifactGroupTabDetailsSchema, ArtifactTabDetailsSchema, TabAttentionKind as ProtoTabAttentionKind, TabAttentionStateSchema, TerminalStateLevelSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { deliverStorageChangeForTests, KEY_TAB_MRU, KEY_TAB_TITLES, localStorageGet, localStorageHas, localStorageSet, mirrorEntryForTests, resetBrowserStorageForTests, resetStorageAccountForTests, setStorageAccountForTests, storageAccountFor, storedKeyFor, TEST_HUB } from '~/lib/browserStorage'
import { kvWriteEpoch } from '~/lib/browserStorageDb'
import { runTestResetHooks } from '~/lib/testResetHooks'
import { inRoot } from '~/test-support/async'
import { makeLayoutTab } from '~/test-support/layoutState'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { agentStateLevelMetadata, createTabMetadataStore, liveTabIds, recordTabAttentionEvent, tabAttentionKey, tabPayloadMetadata, useMetadataSweep } from './tabMetadata.store'

/**
 * Everything about a tab the CRDT does not carry.
 *
 * Ported from the deleted `tab.store.test.ts`, whose setter-no-op-guard cases
 * describe behaviour that moved here wholesale: the "don't churn subscribers on
 * an identical write" rule.
 *
 * One flat map keyed by tab id, spanning every workspace — tab ids are globally
 * unique across the account, so there is no workspace dimension to key by.
 */
const flush = () => new Promise<void>(queueMicrotask)

// The store reads `KEY_TAB_MRU` eagerly on construction now; isolate every test
// so a prior test's stamps cannot leak into the next store's seed.
beforeEach(() => {
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})
afterEach(() => {
  vi.useRealTimers()
  resetBrowserStorageForTests()
  setStorageAccountForTests(TEST_USER_ID)
})

describe('tabMetadata', () => {
  it('stops receiving peer changes after test teardown even without a Solid owner', () => {
    const previous = createTabMetadataStore()
    localStorageSet(KEY_TAB_MRU, { a: 1 })
    deliverStorageChangeForTests(null)
    expect(previous.getMru('a')).toBe(1)

    runTestResetHooks('afterWorkers')
    const current = createTabMetadataStore()
    localStorageSet(KEY_TAB_MRU, { a: 2 })
    deliverStorageChangeForTests(null)
    expect(current.getMru('a')).toBe(2)
    expect(previous.getMru('a')).toBe(1)
  })

  it('keeps the inspected folder separate from the primary and drops it at account end', () => {
    const metadata = createTabMetadataStore()
    metadata.patch('a', {
      workingDir: '/a',
      additionalDirs: ['/b'],
      inspectedRoot: '/b',
    })
    metadata.patch('b', {
      workingDir: '/a',
      additionalDirs: ['/b'],
    })
    metadata.patch('a', { agentStatus: AgentStatus.ACTIVE })
    expect(metadata.get('a')).toMatchObject({
      workingDir: '/a',
      additionalDirs: ['/b'],
      inspectedRoot: '/b',
    })
    expect(metadata.get('b')?.inspectedRoot).toBeUndefined()
    setStorageAccountForTests('another-owner')
    expect(metadata.get('a')?.inspectedRoot).toBeUndefined()
  })

  it('ignores full peer storage invalidation and handles MRU reads and writes without an active storage account', () => {
    const disposes: (() => void)[] = []
    try {
      const store = createRoot((d) => {
        disposes.push(d)
        return createTabMetadataStore()
      })
      // Seed an MRU head while signed in so the next touchMru hits the head-hit fast path (`refreshHeadIfDue`).
      store.touchMru('t1')
      resetStorageAccountForTests()
      expect(() => deliverStorageChangeForTests(null)).not.toThrow()
      expect(() => store.touchMru('t1')).not.toThrow()
      expect(() => store.remove('t1')).not.toThrow()
      expect(() => createRoot((d) => {
        disposes.push(d)
        createTabMetadataStore()
      })).not.toThrow()
    }
    finally {
      for (const dispose of disposes)
        dispose()
    }
  })

  describe('patch', () => {
    it('creates the row when absent and merges into it when present', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'First' })
      expect(m.get('a1')).toEqual({ title: 'First' })

      m.patch('a1', { workingDir: '/repo' })
      expect(m.get('a1')).toEqual({ title: 'First', workingDir: '/repo' })
    })

    // A partial update from one source (a git-status event, say) must not blank
    // fields another source owns — every worker event patches a different
    // subset of the same row.
    it('skips undefined values rather than writing them', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'Keep', workingDir: '/repo' })
      m.patch('a1', { title: undefined, gitToplevel: '/repo' })
      expect(m.get('a1')?.title).toBe('Keep')
      expect(m.get('a1')?.gitToplevel).toBe('/repo')
    })

    // Empty string and 0 are real values, not "absent" — a shell that reports
    // zero columns or an agent renamed to '' must land.
    it('writes falsy values that are not undefined', () => {
      const m = createTabMetadataStore()
      m.patch('t1', { title: 'old', cols: 80 })
      m.patch('t1', { title: '', cols: 0 })
      expect(m.get('t1')?.title).toBe('')
      expect(m.get('t1')?.cols).toBe(0)
    })

    /**
     * The worker re-decodes and re-ships whole payloads on every push, so an
     * unchanged repo or catalog arrives as an equal-but-FRESH object. A `Tab` is
     * a join result compared with `shallowEqual` and `<For>` keys its rows by
     * that identity, so writing one back re-keys the tab and tears down every
     * row rendered from it -- including the chat pane, mid-selection.
     */
    it('reuses an option-group array whose groups are all the same objects', () => {
      const m = createTabMetadataStore()
      const groups = [
        create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
      ]
      m.patch('a1', { optionGroups: groups })
      const stored = unwrap(m.get('a1')!).optionGroups

      // What `mergeStableOptionGroupRefs` produces: a new array, same elements.
      m.patch('a1', {
        optionGroups: [...groups],
      })

      expect(unwrap(m.get('a1')!).optionGroups, 'element identity is what consumers key on').toBe(stored)
    })

    it('preserves an artifact address across equal private payloads and accepts a changed source', () => {
      const store = createTabMetadataStore()
      const address = (tabId: string) => create(ArtifactAddressSchema, {
        ref: { artifactId: 'a1', revisionId: 'r2' },
        source: {
          reference: { case: 'tabId', value: tabId },
        },
      })

      store.patch('viewer', {
        artifactAddress: address('viewer'),
      })
      const storedAddress = store.get('viewer')?.artifactAddress
      store.patch('viewer', {
        artifactAddress: address('viewer'),
      })
      expect(store.get('viewer')?.artifactAddress).toBe(storedAddress)

      store.patch('viewer', {
        artifactAddress: address('replacement'),
      })
      expect(store.get('viewer')?.artifactAddress?.source?.reference.value).toBe('replacement')
    })

    it('clears stale artifact revision ordinal and origin agent when artifactAddress switches revisions', () => {
      const store = createTabMetadataStore()
      const addr = (revisionId: string) => create(ArtifactAddressSchema, {
        ref: { artifactId: 'a1', revisionId },
        source: {
          reference: { case: 'tabId', value: 'viewer' },
        },
      })

      store.patch('viewer', {
        artifactAddress: addr('rev-1'),
        artifactRevisionOrdinal: 1n,
        artifactOriginAgentId: 'agent-a',
      })
      // Patching the same revisionId preserves ordinal and origin agent.
      store.patch('viewer', {
        artifactAddress: addr('rev-1'),
      })
      expect(store.get('viewer')?.artifactRevisionOrdinal).toBe(1n)
      expect(store.get('viewer')?.artifactOriginAgentId).toBe('agent-a')

      // Switching to a different revisionId clears stale ordinal and origin agent unless explicitly provided.
      store.patch('viewer', {
        artifactAddress: addr('rev-2'),
      })
      expect(store.get('viewer')?.artifactRevisionOrdinal).toBeUndefined()
      expect(store.get('viewer')?.artifactOriginAgentId).toBeUndefined()

      // Explicitly providing new ordinal/origin alongside a revision switch writes the new values.
      store.patch('viewer', {
        artifactAddress: addr('rev-3'),
        artifactRevisionOrdinal: 3n,
        artifactOriginAgentId: 'agent-b',
      })
      expect(store.get('viewer')?.artifactRevisionOrdinal).toBe(3n)
      expect(store.get('viewer')?.artifactOriginAgentId).toBe('agent-b')
    })

    it.each(['revoke', 'snapshot'])('keeps a streamed artifact subject to %s after merging a unary response', (mode) => {
      const store = createTabMetadataStore()
      const source = { workerId: 'w', type: TabType.ARTIFACT }
      store.patchPayload('viewer', { artifactOriginAgentId: 'agent' }, { source })
      store.patchPayload('viewer', { artifactRevisionOrdinal: 2n })
      expect(store.get('viewer')?.artifactRevisionOrdinal).toBe(2n)
      if (mode === 'revoke')
        store.revokePayload('w', 'viewer', TabType.ARTIFACT, undefined)
      else
        store.reconcilePayloads('w', new Set(), {})
      expect(store.get('viewer')).toBeUndefined()
    })

    it('writes an option-group array whose groups changed', () => {
      const m = createTabMetadataStore()
      m.patch('a1', {
        optionGroups: [
          create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
        ],
      })
      const stored = unwrap(m.get('a1')!).optionGroups

      m.patch('a1', {
        optionGroups: [
          create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'sonnet' }),
        ],
      })

      expect(unwrap(m.get('a1')!).optionGroups).not.toBe(stored)
    })

    it('reuses an equal option-values record', () => {
      const m = createTabMetadataStore()
      m.patch('a1', {
        optionValues: { model: 'opus', effort: 'high' },
      })
      const stored = unwrap(m.get('a1')!).optionValues

      m.patch('a1', {
        optionValues: { model: 'opus', effort: 'high' },
      })
      expect(unwrap(m.get('a1')!).optionValues).toBe(stored)

      m.patch('a1', {
        optionValues: { model: 'sonnet', effort: 'high' },
      })
      expect(unwrap(m.get('a1')!).optionValues, 'a changed value must land').not.toBe(stored)
    })

    // A record that LOST a key is a real change even though every surviving key
    // still matches -- `shallowEqual` compares key counts before values.
    it('writes an option-values record that dropped a key', () => {
      const m = createTabMetadataStore()
      m.patch('a1', {
        optionValues: { model: 'opus', effort: 'high' },
      })
      const stored = unwrap(m.get('a1')!).optionValues

      m.patch('a1', {
        optionValues: { model: 'opus' },
      })
      expect(unwrap(m.get('a1')!).optionValues).not.toBe(stored)
      expect(m.get('a1')?.optionValues).toEqual({ model: 'opus' })
    })

    /**
     * `screen` is a `Uint8Array`, and a per-key compare on one would allocate an
     * index string PER BYTE of a serialized scrollback. The writer REPLACES the
     * buffer rather than mutating it, so reference identity is both the correct
     * test and the only affordable one.
     */
    it('compares a screen buffer by reference, never by content', () => {
      const m = createTabMetadataStore()
      const first = new Uint8Array([1, 2, 3])
      m.patch('t1', { screen: first })

      const equalButFresh = new Uint8Array([1, 2, 3])
      m.patch('t1', { screen: equalButFresh })

      expect(unwrap(m.get('t1')!).screen, 'a fresh buffer is a real update').toBe(equalButFresh)
    })

    it('returns undefined for a tab it has never seen', () => {
      expect(createTabMetadataStore().get('ghost')).toBeUndefined()
    })

    it('keeps rows for different tabs independent', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'One' })
      m.patch('a2', { title: 'Two' })
      expect(m.get('a1')?.title).toBe('One')
      expect(m.get('a2')?.title).toBe('Two')
    })

    // The no-op guard the old store's setters carried. Solid's fine-grained
    // store only notifies subscribers of fields that actually change, so
    // re-writing an identical value must not wake the sidebar, the tab strip
    // and every tooltip on each poll.
    it('does not notify subscribers when the value is unchanged', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        m.patch('a1', { title: 'Same' })

        let runs = 0
        createEffect(() => {
          void m.state.byTabId.a1?.title
          runs++
        })
        await flush()
        const baseline = runs

        m.patch('a1', { title: 'Same' })
        await flush()
        expect(runs).toBe(baseline)

        m.patch('a1', { title: 'Different' })
        await flush()
        expect(runs).toBeGreaterThan(baseline)
        dispose()
      })
    })

    it('does not notify a field subscriber when a SIBLING field changes', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        m.patch('a1', { title: 'Same', cols: 80 })

        let runs = 0
        createEffect(() => {
          void m.state.byTabId.a1?.title
          runs++
        })
        await flush()
        const baseline = runs

        m.patch('a1', { cols: 120 })
        await flush()

        expect(runs).toBe(baseline)
        dispose()
      })
    })

    it('reuses an equal startupPrompt reference and writes when promptId, title, steps, or null changes', () => {
      const m = createTabMetadataStore()
      const first = create(AgentStartupPromptSchema, {
        promptId: 'p1',
        title: 'Keychain access',
        description: 'Need access',
        steps: ['Step 1', 'Step 2'],
        note: 'Note',
        confirmLabel: 'Proceed',
        cancelLabel: 'Cancel',
      })
      m.patch('a1', { startupPrompt: first })
      const stored = unwrap(m.get('a1')!).startupPrompt

      m.patch('a1', {
        startupPrompt: create(AgentStartupPromptSchema, {
          promptId: 'p1',
          title: 'Keychain access',
          description: 'Need access',
          steps: ['Step 1', 'Step 2'],
          note: 'Note',
          confirmLabel: 'Proceed',
          cancelLabel: 'Cancel',
        }),
      })
      expect(unwrap(m.get('a1')!).startupPrompt).toBe(stored)

      // Changed step lands as a new reference.
      m.patch('a1', {
        startupPrompt: create(AgentStartupPromptSchema, {
          promptId: 'p1',
          title: 'Keychain access',
          description: 'Need access',
          steps: ['Step 1', 'Step 2 updated'],
          note: 'Note',
          confirmLabel: 'Proceed',
          cancelLabel: 'Cancel',
        }),
      })
      expect(unwrap(m.get('a1')!).startupPrompt).not.toBe(stored)
      expect(m.get('a1')?.startupPrompt?.steps).toEqual(['Step 1', 'Step 2 updated'])

      // Changed promptId / title lands.
      const afterStep = unwrap(m.get('a1')!).startupPrompt
      m.patch('a1', {
        startupPrompt: create(AgentStartupPromptSchema, {
          promptId: 'p2',
          title: 'Updated title',
          description: 'Need access',
          steps: ['Step 1', 'Step 2 updated'],
          note: 'Note',
          confirmLabel: 'Proceed',
          cancelLabel: 'Cancel',
        }),
      })
      expect(unwrap(m.get('a1')!).startupPrompt).not.toBe(afterStep)
      expect(m.get('a1')?.startupPrompt?.promptId).toBe('p2')

      // Explicit null clears.
      m.patch('a1', { startupPrompt: null })
      expect(m.get('a1')?.startupPrompt).toBeNull()
    })

    // Each ListAgents reply brings the presets as new messages, although a
    // provider's presets never change, so an equal list keeps the stored one.
    it('reuses an equal permissionPresets list and writes a changed one', () => {
      const m = createTabMetadataStore()
      const presets = (mode: string) => [
        create(PermissionPresetSchema, {
          kind: PermissionPresetKind.SMART,
          options: { permissionMode: 'auto' },
        }),
        create(PermissionPresetSchema, {
          kind: PermissionPresetKind.BYPASS,
          options: { permissionMode: mode },
        }),
      ]
      m.patch('a1', {
        permissionPresets: presets('bypassPermissions'),
      })
      const stored = unwrap(m.get('a1')!).permissionPresets

      m.patch('a1', {
        permissionPresets: presets('bypassPermissions'),
      })
      expect(unwrap(m.get('a1')!).permissionPresets).toBe(stored)

      m.patch('a1', {
        permissionPresets: presets('yolo'),
      })
      expect(unwrap(m.get('a1')!).permissionPresets).not.toBe(stored)
      expect(m.get('a1')?.permissionPresets?.[1]?.options).toEqual({ permissionMode: 'yolo' })

      m.patch('a1', { permissionPresets: [] })
      expect(m.get('a1')?.permissionPresets).toEqual([])
    })
  })

  /**
   * The count of live status events that a tab applied. A reader that fetches a
   * snapshot compares it across the request to learn whether the live stream
   * wrote a status while the reply was pending.
   */
  describe('patchLiveStatus and liveStatusEpoch', () => {
    it('is zero for a tab that applied no event', () => {
      const m = createTabMetadataStore()
      expect(m.liveStatusEpoch('a1')).toBe(0)
      m.patch('a1', { title: 'One' })
      expect(m.liveStatusEpoch('a1')).toBe(0)
    })

    it('writes the fields like patch does and advances the epoch by one per event', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.STARTING, title: 'One' })
      expect(m.get('a1')).toEqual({ agentStatus: AgentStatus.STARTING, title: 'One' })
      expect(m.liveStatusEpoch('a1')).toBe(1)

      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      expect(m.get('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
      expect(m.get('a1')?.title).toBe('One')
      expect(m.liveStatusEpoch('a1')).toBe(2)
    })

    // The worker re-ships its whole status on every push, so an event often
    // repeats the status that the tab holds. A reply that was pending is still
    // older than that event, so the epoch counts events and not changes.
    it('counts an event that repeats the stored status', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      expect(m.liveStatusEpoch('a1')).toBe(2)
    })

    it('does not advance on patch or patchExisting', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      m.patch('a1', { agentStatus: AgentStatus.INACTIVE })
      m.patchExisting('a1', { agentStatus: AgentStatus.STARTING })
      expect(m.liveStatusEpoch('a1')).toBe(1)
    })

    it('counts each tab on its own', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      expect(m.liveStatusEpoch('a1')).toBe(1)
      expect(m.liveStatusEpoch('a2')).toBe(0)
    })

    it('does not make the epoch reactive state', () => {
      createRoot((dispose) => {
        const m = createTabMetadataStore()
        m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
        let runs = 0
        createEffect(() => {
          void m.get('a1')?.agentStatus
          runs += 1
        })
        const baseline = runs
        // The same status again: the row is equal, so no reader re-runs.
        m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
        expect(runs).toBe(baseline)
        expect(m.liveStatusEpoch('a1')).toBe(2)
        dispose()
      })
    })

    it('resets when the row is removed or dropped', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('removed', { agentStatus: AgentStatus.ACTIVE })
      m.patchLiveStatus('dropped', { agentStatus: AgentStatus.ACTIVE })
      m.patchLiveStatus('kept', { agentStatus: AgentStatus.ACTIVE })

      m.remove('removed')
      m.dropTabs(new Set(['dropped']))

      expect(m.liveStatusEpoch('removed')).toBe(0)
      expect(m.liveStatusEpoch('dropped')).toBe(0)
      expect(m.liveStatusEpoch('kept')).toBe(1)
    })
  })

  /**
   * The count of live events that carried an option-group catalog. It is apart
   * from the status count: a STARTING event carries no catalog, and a settings
   * refresh carries a catalog and no status.
   */
  describe('patchLive and liveCatalogEpoch', () => {
    const groups = () => [
      create(AvailableOptionGroupSchema, { id: 'model', currentValue: 'opus' }),
    ]

    it('is zero for a tab that applied no catalog', () => {
      const m = createTabMetadataStore()
      expect(m.liveCatalogEpoch('a1')).toBe(0)
      m.patch('a1', {
        optionGroups: groups(),
      })
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      expect(m.liveCatalogEpoch('a1')).toBe(0)
    })

    it('writes the fields like patch does and advances only the count that it lists', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', {
        optionGroups: groups(),
      }, ['catalog'])
      expect(m.get('a1')?.optionGroups?.[0]?.id).toBe('model')
      expect(m.liveCatalogEpoch('a1')).toBe(1)
      expect(m.liveStatusEpoch('a1')).toBe(0)

      m.patchLive('a1', { agentStatus: AgentStatus.ACTIVE }, ['status'])
      expect(m.liveCatalogEpoch('a1')).toBe(1)
      expect(m.liveStatusEpoch('a1')).toBe(1)
    })

    it('advances both counts for an event that carries a status and a catalog', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', {
        agentStatus: AgentStatus.ACTIVE,
        optionGroups: groups(),
      }, ['status', 'catalog'])
      expect(m.liveStatusEpoch('a1')).toBe(1)
      expect(m.liveCatalogEpoch('a1')).toBe(1)
    })

    it('advances neither count for an event that lists nothing', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', { gitToplevel: '/repo' }, [])
      expect(m.get('a1')?.gitToplevel).toBe('/repo')
      expect(m.liveStatusEpoch('a1')).toBe(0)
      expect(m.liveCatalogEpoch('a1')).toBe(0)
    })

    it('leaves the catalog count alone for patchLiveStatus', () => {
      const m = createTabMetadataStore()
      m.patchLiveStatus('a1', { agentStatus: AgentStatus.ACTIVE })
      expect(m.liveStatusEpoch('a1')).toBe(1)
      expect(m.liveCatalogEpoch('a1')).toBe(0)
    })

    // The worker re-ships the whole catalog on a status push, so an event often
    // repeats the catalog that the tab holds. A reply that was pending is still
    // older than that event, so the count counts events and not changes.
    it('counts an event that repeats the stored catalog', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', {
        optionGroups: groups(),
      }, ['catalog'])
      m.patchLive('a1', {
        optionGroups: groups(),
      }, ['catalog'])
      expect(m.liveCatalogEpoch('a1')).toBe(2)
    })

    it('does not advance on patch or patchExisting', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', {
        optionGroups: groups(),
      }, ['catalog'])
      m.patch('a1', {
        optionGroups: groups(),
      })
      m.patchExisting('a1', {
        optionGroups: groups(),
      })
      expect(m.liveCatalogEpoch('a1')).toBe(1)
    })

    it('counts each tab on its own', () => {
      const m = createTabMetadataStore()
      m.patchLive('a1', {
        optionGroups: groups(),
      }, ['catalog'])
      expect(m.liveCatalogEpoch('a1')).toBe(1)
      expect(m.liveCatalogEpoch('a2')).toBe(0)
    })

    it('resets both counts when the row is removed or dropped', () => {
      const m = createTabMetadataStore()
      for (const id of ['removed', 'dropped', 'kept']) {
        m.patchLive(id, {
          agentStatus: AgentStatus.ACTIVE,
          optionGroups: groups(),
        }, ['status', 'catalog'])
      }

      m.remove('removed')
      m.dropTabs(new Set(['dropped']))

      expect(m.liveCatalogEpoch('removed')).toBe(0)
      expect(m.liveStatusEpoch('removed')).toBe(0)
      expect(m.liveCatalogEpoch('dropped')).toBe(0)
      expect(m.liveStatusEpoch('dropped')).toBe(0)
      expect(m.liveCatalogEpoch('kept')).toBe(1)
      expect(m.liveStatusEpoch('kept')).toBe(1)
    })
  })

  describe('remove', () => {
    it('drops the row', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'One' })
      m.remove('a1')
      expect(m.get('a1')).toBeUndefined()
    })

    it('is a no-op for an unknown id', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'One' })
      m.remove('ghost')
      expect(m.get('a1')?.title).toBe('One')
    })
  })

  /**
   * The projection is the authority on what still exists, so rows for
   * tombstoned tabs are swept against its tab set rather than removed by each
   * close path.
   */
  describe('dropTabs', () => {
    it('drops exactly the specified rows, and nothing else', () => {
      const m = createTabMetadataStore()
      m.patch('alive', { title: 'A' })
      m.patch('dead', { title: 'B' })

      m.dropTabs(new Set(['dead']))

      expect(m.get('alive')?.title).toBe('A')
      expect(m.get('dead')).toBeUndefined()
    })

    it('is a no-op for an empty set', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'A' })
      m.dropTabs(new Set())
      expect(m.get('a1')?.title).toBe('A')
    })

    it('ignores an id it holds no row for', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'A' })
      m.dropTabs(new Set(['ghost', 'a1']))
      expect(m.get('a1')).toBeUndefined()
    })

    describe('for a subagent', () => {
      const child = (title: string) => create(AgentStateLevelSchema, { agentId: 'child', parentAgentId: 'root', title })

      it('keeps the Worker state and clears what belongs to the closed view', () => {
        vi.useFakeTimers()
        createRoot((dispose) => {
          try {
            const m = createTabMetadataStore()
            m.applyAgentStateLevel('w1', child('Review'))
            m.patch('child', {
              attentionEvent: { kind: 'completed', at: 1 },
              inspectedRoot: '/elsewhere',
            })
            m.touchMru('child')
            vi.advanceTimersByTime(500)
            expect(localStorageGet(KEY_TAB_MRU)).toEqual({ child: 1 })

            m.dropTabs(new Set(['child']))

            const row = m.get('child')
            expect(row).toMatchObject({ title: 'Review', parentAgentId: 'root', hydrated: true })
            expect(m.getMru('child')).toBeUndefined()
            expect(row).not.toHaveProperty('attentionEvent')
            expect(row).not.toHaveProperty('inspectedRoot')
            expect(localStorageGet(KEY_TAB_MRU) ?? {}).toEqual({})
            expect(m.getCachedTitle('child')).toBe('Review')
          }
          finally {
            dispose()
          }
        })
      })

      it('still lets the Worker update and remove the row', () => {
        const m = createTabMetadataStore()
        m.applyAgentStateLevel('w1', child('Review'))
        m.dropTabs(new Set(['child']))

        m.applyAgentStateLevel('w1', child('Review again'))
        expect(m.get('child')?.title).toBe('Review again')
        m.removeAgentState('w1', 'child')
        expect(m.get('child')).toBeUndefined()
        expect(m.getCachedTitle('child')).toBeUndefined()
      })

      // Nothing would ever reclaim such a row, because the Worker sends a
      // removal only for an agent that it reported.
      it('drops a row that this client seeded and no Worker reported', () => {
        const m = createTabMetadataStore()
        m.patch('child', { title: 'Review', parentAgentId: 'root' })
        m.dropTabs(new Set(['child']))
        expect(m.get('child')).toBeUndefined()
      })

      it('drops a row that the Worker already removed and this client wrote again', () => {
        const m = createTabMetadataStore()
        m.applyAgentStateLevel('w1', child('Review'))
        m.removeAgentState('w1', 'child')
        m.patch('child', { title: 'Late', parentAgentId: 'root' })
        m.dropTabs(new Set(['child']))
        expect(m.get('child')).toBeUndefined()
      })

      it('reports only the tabs that ended', () => {
        const m = createTabMetadataStore()
        m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'root', title: 'Root' }))
        m.applyAgentStateLevel('w1', child('Review'))
        expect(m.endedTabs(new Set(['root', 'child', 'unknown']))).toEqual(new Set(['root', 'unknown']))
        m.removeAgentState('w1', 'child')
        expect(m.endedTabs(new Set(['child']))).toEqual(new Set(['child']))
      })

      // The sweep calls both from inside its effect. A tracked read of the row
      // would run the sweep again for each later change of that row.
      it('does not subscribe the caller to the row', () => {
        const m = createTabMetadataStore()
        m.applyAgentStateLevel('w1', child('Review'))
        let runs = 0
        const dispose = createRoot((dispose) => {
          createEffect(() => {
            runs++
            m.endedTabs(new Set(['child']))
            m.dropTabs(new Set(['child']))
          })
          return dispose
        })
        expect(runs).toBe(1)
        m.patch('child', { parentAgentId: 'other-root' })
        m.removeAgentState('w1', 'child')
        expect(runs).toBe(1)
        dispose()
      })

      it('drops an ordinary agent in the same call', () => {
        const m = createTabMetadataStore()
        m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'root', title: 'Root' }))
        m.applyAgentStateLevel('w1', child('Review'))
        m.dropTabs(new Set(['root', 'child']))
        expect(m.get('root')).toBeUndefined()
        expect(m.getCachedTitle('root')).toBeUndefined()
        expect(m.get('child')?.title).toBe('Review')
      })
    })
  })

  /**
   * Which tabs the CRDT still has.
   *
   * The distinction this encodes cost a real bug: keyed on the projection's
   * `ownedTabs` instead, closing a tile silently deleted the surviving tab's
   * title and terminal scrollback, because the tab left the projection for the
   * one tick its tile chain was mid-migration.
   */
  describe('liveTabIds', () => {
    it('counts every tab the CRDT has a record for', () => {
      expect(liveTabIds({
        tabs: { a1: {}, t1: {} },
      })).toEqual(new Set(['a1', 't1']))
    })

    it('is empty for a state with no tabs', () => {
      expect(liveTabIds({ tabs: {} })).toEqual(new Set())
    })

    // The whole point: existence does not depend on the tile resolving. A tab
    // pointed at a tile that has not materialized yet is still the user's tab.
    it('counts a tab whose tile is unresolvable', () => {
      const state = {
        tabs: {
          stranded: {
            tileId: { value: 'not-a-real-tile' },
          },
        },
      }
      expect(liveTabIds(state as never).has('stranded')).toBe(true)
    })

    it('returns every tab present in state.tabs and excludes removed ones', () => {
      const state = {
        tabs: {
          alive: { tabId: 'alive' },
        },
      }
      expect(liveTabIds(state as never)).toEqual(new Set(['alive']))
    })
  })

  /**
   * The sweep as it actually runs: a memo over the layout state feeding an effect.
   *
   * The rule the effect adds to `liveTabIds` is the load-bearing part. A row is
   * retired when its tab WAS live and stopped being live, never merely because
   * it is not live now -- every open path writes a tab's metadata BEFORE
   * the tab lands in layout state, so a tick landing in that window used
   * to delete the row of a tab that was about to exist.
   */
  describe('useMetadataSweep', () => {
    interface SweepState { tabs: Record<string, object> }

    it.each(['layout returns', 'workspace is removed'])('keeps private paths while the workspace layout is unavailable (%s)', async (exit) => {
      await inRoot(async () => {
        const metadata = createTabMetadataStore()
        const before = makeLayoutTab({ tabId: 'tab', workspaceId: 'before' })
        const moved = { ...before, workspaceId: 'archive' }
        const [state, setState] = createSignal<LayoutState>({
          userId: TEST_USER_ID,
          rev: 0n,
          tabs: { tab: before },
          workspaces: {},
          nodes: {},
          floatingWindows: {},
        })
        const [unavailableWorkspace, setUnavailableWorkspace] = createSignal<string>()
        const onRetire = vi.fn()
        const opts = {
          isBootstrapped: () => true,
          workspaceLayoutUnavailable: (id: string) => unavailableWorkspace() === id,
          onRetire,
        }
        useMetadataSweep(state, metadata, opts)
        metadata.patch('tab', { workingDir: '/folder', hydrated: true })
        await flush()

        // The tab can transfer without changing the set of tab IDs.
        setState(current => ({ ...current, tabs: { tab: moved } }))
        batch(() => {
          setUnavailableWorkspace('archive')
          setState(current => ({ ...current, tabs: {} }))
        })
        expect(metadata.get('tab')).toMatchObject({ workingDir: '/folder', hydrated: true })
        expect(onRetire).not.toHaveBeenCalled()

        if (exit === 'layout returns') {
          batch(() => {
            setUnavailableWorkspace(undefined)
            setState(current => ({ ...current, tabs: { tab: moved } }))
          })
          expect(metadata.get('tab')).toMatchObject({ workingDir: '/folder', hydrated: true })
          setState(current => ({ ...current, tabs: {} }))
        }
        else {
          setUnavailableWorkspace(undefined)
        }
        expect(onRetire).toHaveBeenCalledExactlyOnceWith(new Set(['tab']), new Set(['tab']))
        expect(metadata.get('tab')).toBeUndefined()
      })
    })

    it('spares a row written before its tab reaches layout state, and retires it once closed', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({ tabs: {} })
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
        })
        await flush()

        // The open path's order: the row first, then the tab enters layout state.
        m.patch('f1', { title: 'file.txt', fileViewMode: 'unified-diff' })

        // An unrelated update lands in that window. This is what used to delete
        // the row: `f1` was not live, so it was retired -- and the file then
        // opened with no view mode and no diff-mode toolbar.
        setState({
          tabs: { other: {} },
        })
        await flush()
        expect(m.get('f1')?.fileViewMode, 'the row survives the window').toBe('unified-diff')

        // The tab itself lands.
        setState({
          tabs: { other: {}, f1: {} },
        })
        await flush()
        expect(m.get('f1')?.fileViewMode).toBe('unified-diff')

        // Closing it deletes the record, which IS what retires the row.
        setState({
          tabs: {
            other: {},
          },
        })
        await flush()
        expect(m.get('f1'), 'deleting the tab reclaims the row').toBeUndefined()
        expect(m.get('other'), 'and only that row').toBeUndefined()

        dispose()
      })
    })

    /**
     * The OTHER way a tab leaves. `consumeEntityRemoved` DELETES the record
     * rather than tombstoning it, for a workspace that moved out of this
     * subscriber's allowed set -- so a sweep that only looked for tombstones
     * would leak every one of those rows, terminal scrollback included.
     */
    it('retires a row whose record the CRDT deleted outright', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({
          tabs: { t1: {} },
        })
        const retired: string[] = []
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
          onRetire: ids => retired.push(...ids),
        })
        m.patch('t1', {
          title: 'shell',
          screen: new Uint8Array(1024),
        })
        await flush()
        expect(m.get('t1')?.title).toBe('shell')

        setState({ tabs: {} })
        await flush()
        expect(m.get('t1')).toBeUndefined()
        expect(retired).toEqual(['t1'])

        dispose()
      })
    })

    it('retires rows when the storage account is composed around the state\'s raw Hub user id', async () => {
      // The store tracks the STORAGE account -- `hub/user`, the namespace its
      // rows live in -- while `LayoutState.userId` keeps the raw Hub user id
      // copied off the layout snapshot. The memo compares the two to
      // decide whether the layout state is these rows' account, so it must take
      // the user id the account identifies: the two values themselves never match,
      // and no row is ever retired.
      setStorageAccountForTests(TEST_USER_ID)
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        expect(m.state.userId).toBe(storageAccountFor(TEST_HUB, TEST_USER_ID))
        const [state, setState] = createSignal<SweepState>({
          tabs: { t1: {} },
        })
        const retired: string[] = []
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: TEST_USER_ID, ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
          onRetire: ids => retired.push(...ids),
        })
        m.patch('t1', { title: 'shell' })
        await flush()
        expect(m.get('t1')?.title).toBe('shell')

        setState({ tabs: {} })
        await flush()
        expect(m.get('t1')).toBeUndefined()
        expect(retired).toEqual(['t1'])

        dispose()
      })
    })

    /**
     * A quake terminal's companion shell has NO CRDT record: it belongs to an
     * agent tab, not to a tile, so the live set can never contain its id.
     *
     * Its metadata row -- the status, the dimensions, the 100 KB screen -- must
     * therefore survive every live-set change, because "was live, now is not"
     * is never true for it. The sweep gets that right by construction, since an
     * id enters `seen` only by being reported live, and this is the case that
     * locks it in: the alternative rule ("retire whatever is not live") would
     * take the row of a shell that the user types in.
     */
    it('leaves a row that no CRDT record backs, across a live-set change', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({
          tabs: { a1: {} },
        })
        const retired: string[] = []
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
          onRetire: ids => retired.push(...ids),
        })
        await flush()

        m.patch('quake-1', {
          title: 'zsh',
          screen: new Uint8Array(64),
        })
        setState({
          tabs: { a1: {}, a2: {} },
        })
        await flush()
        expect(m.get('quake-1')?.title, 'a companion survives a tab arriving').toBe('zsh')

        // And the edge the companion's OWNER leaves on, which is the one that
        // does end it -- through `onRetire`, which gives the owner agent tab.
        setState({
          tabs: { a2: {} },
        })
        await flush()
        expect(retired).toEqual(['a1'])
        expect(m.get('quake-1')?.title, 'the sweep never touches the companion row itself').toBe('zsh')

        dispose()
      })
    })

    // A tab that leaves and returns through authenticated placement must be sweepable
    // again, which it is only if the revive puts it back among the seen ids.
    it('retires a revived tab a second time', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({
          tabs: { a1: {} },
        })
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
        })
        await flush()

        setState({
          tabs: {},
        })
        await flush()

        // Revived: the tab re-enters layout state and is re-titled.
        setState({
          tabs: { a1: {} },
        })
        await flush()
        m.patch('a1', { title: 'Back' })
        expect(m.get('a1')?.title).toBe('Back')

        setState({
          tabs: {},
        })
        await flush()
        expect(m.get('a1')).toBeUndefined()

        dispose()
      })
    })

    /**
     * The sweep retires an id ONCE and forgets it, so a write that lands after
     * that point would strand a row nothing can ever reclaim. The terminal
     * screen sink is that writer: `disposeTerminalInstance` defers to a
     * microtask, so for a terminal closed on ANOTHER device it runs after the
     * tombstone already swept the row.
     *
     * `patchExisting` is what closes it -- the sink creates no row for a tab
     * that is gone. `patch` must keep creating them, because every open path
     * writes a tab's metadata BEFORE the op that creates it.
     */
    it('does not resurrect a swept row when a late writer patches it', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({
          tabs: { t1: {} },
        })
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, {
          isBootstrapped: () => true,
        })
        m.patch('t1', {
          title: 'shell',
          screen: new Uint8Array(1024),
        })
        await flush()

        // Closed on another device: the record is removed and the row goes.
        setState({
          tabs: {},
        })
        await flush()
        expect(m.get('t1')).toBeUndefined()

        // The unmount's deferred capture lands AFTER that.
        m.patchExisting('t1', {
          screen: new Uint8Array(4096),
        })
        expect(m.get('t1'), 'a late capture does not re-create the row').toBeUndefined()

        // And no later sweep can reach it, which is why the WRITE had to be the
        // thing that declined: the id left the live set for good, so a `patch`
        // here strands its row for the life of the page. That contrast is the
        // whole reason the sink uses `patchExisting`.
        m.patch('t1', {
          screen: new Uint8Array(4096),
        })
        expect(m.get('t1'), 'patch still creates -- open paths depend on it').toBeDefined()
        setState({ tabs: {} })
        await flush()
        expect(m.get('t1'), 'and no sweep can ever reclaim what patch created').toBeDefined()

        dispose()
      })
    })

    /**
     * The rows the store restores from the persisted MRU map belong to tabs that
     * were live in an EARLIER session. Retiring only ids seen live in THIS one
     * left them permanently: a tab closed on another device while this page was
     * away is never reported live, so it could never be retired either, and
     * `mruSnapshot` re-persisted its stamp on every write.
     */
    it('retires a row restored from the persisted MRU for a tab that is gone', async () => {
      localStorageSet(KEY_TAB_MRU, { gone: 4, kept: 5 })
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        expect(m.getMru('gone'), 'seeded from the persisted MRU').toBe(4)

        const [state, setState] = createSignal<SweepState>({ tabs: {} })
        const [bootstrapped, setBootstrapped] = createSignal(false)
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, { isBootstrapped: bootstrapped })
        await flush()

        // Before bootstrap, a cold start publishes an EMPTY tab set before the
        // server fills it. Retiring against that would drop arriving tabs.
        expect(m.getMru('kept'), 'an unbootstrapped empty state retires nothing').toBe(5)

        batch(() => {
          setState({
            tabs: { kept: {} },
          })
          setBootstrapped(true)
        })
        await flush()
        expect(m.getMru('gone'), 'a seeded stamp with no live tab is reclaimed').toBeUndefined()
        expect(m.getMru('kept'), 'and one whose tab did arrive is kept').toBe(5)

        dispose()
      })
    })

    it('preserves unseen MRU tabs during a stale pre-bootstrap checkpoint and sweeps only genuinely deleted ones after bootstrap', async () => {
      localStorageSet(KEY_TAB_MRU, { kept: 1, unseenInCheckpoint: 2, deletedElsewhere: 3 })
      await inRoot(async () => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({
          tabs: { kept: {} },
        })
        const [bootstrapped, setBootstrapped] = createSignal(false)
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, m, { isBootstrapped: bootstrapped })
        await flush()

        expect(m.getMru('unseenInCheckpoint')).toBe(2)
        expect(localStorageGet(KEY_TAB_MRU)).toEqual({ kept: 1, unseenInCheckpoint: 2, deletedElsewhere: 3 })

        batch(() => {
          setState({
            tabs: { kept: {}, unseenInCheckpoint: {} },
          })
          setBootstrapped(true)
        })
        await flush()

        expect(m.getMru('kept')).toBe(1)
        expect(m.getMru('unseenInCheckpoint')).toBe(2)
        expect(m.getMru('deletedElsewhere')).toBeUndefined()
        expect(localStorageGet(KEY_TAB_MRU)).toEqual({ kept: 1, unseenInCheckpoint: 2 })
      })
    })

    it('retires stale seeded MRU entries and removes KEY_TAB_MRU when a bootstrapped user has zero tabs', async () => {
      localStorageSet(KEY_TAB_MRU, { stale: 1 })
      await inRoot(async () => {
        const m = createTabMetadataStore()
        const [state] = createSignal<SweepState>({ tabs: {} })
        useMetadataSweep(() => ({
          userId: 'usertest',
          ...state(),
        }) as never, m, {
          isBootstrapped: () => true,
        })
        await flush()

        expect(m.get('stale')).toBeUndefined()
        expect(localStorageGet(KEY_TAB_MRU)).toBeUndefined()
        expect(localStorageHas(KEY_TAB_MRU)).toBe(false)
      })
    })

    it('retires warm-checkpoint tabs absent from KEY_TAB_MRU when canonical bootstrap arrives without them', async () => {
      await inRoot(async () => {
        const m = createTabMetadataStore()
        const [bootstrapped, setBootstrapped] = createSignal(false)
        const [state, setState] = createSignal<SweepState>({
          tabs: {
            warmOnly: {},
            kept: {},
          },
        })
        const retired: string[] = []
        useMetadataSweep(() => ({
          userId: 'usertest',
          ...state(),
        }) as never, m, {
          isBootstrapped: bootstrapped,
          onRetire: ids => retired.push(...ids),
        })

        // Pre-bootstrap hydrator populates metadata for a warm-checkpoint tab not in KEY_TAB_MRU.
        m.patch('warmOnly', { title: 'stale-checkpoint-tab' })
        await flush()
        expect(m.get('warmOnly')?.title).toBe('stale-checkpoint-tab')

        // Canonical bootstrap lands without warmOnly (closed elsewhere while offline).
        batch(() => {
          setState({
            tabs: {
              kept: {},
            },
          })
          setBootstrapped(true)
        })
        await flush()

        expect(retired).toEqual(['warmOnly'])
        expect(m.get('warmOnly')).toBeUndefined()
      })
    })

    // The memo compares the live tab-id SET, so the ~60 batches/s a tile
    // drag emits -- none of which create or retire a tab -- must not re-run it.
    it('does not re-run while the live set is unchanged', async () => {
      await createRoot(async (dispose) => {
        const m = createTabMetadataStore()
        const [state, setState] = createSignal<SweepState>({ tabs: {} }, { equals: false })
        let sweeps = 0
        const counting = {
          ...m,
          dropTabs(retired: Set<string>) {
            sweeps++
            m.dropTabs(retired)
          },
        }
        useMetadataSweep(() => {
          const value = state()
          return value
            ? { userId: 'usertest', ...value } as never
            : null
        }, counting as never, {
          isBootstrapped: () => true,
        })
        setState({
          tabs: { a: {}, b: {} },
        })
        await flush()
        const baseline = sweeps

        for (let i = 0; i < 5; i++) {
          setState({
            tabs: { a: {}, b: {} },
          })
          await flush()
        }
        expect(sweeps, 'an unchanged live set re-runs nothing').toBe(baseline)

        setState({
          tabs: {
            a: {},
          },
        })
        await flush()
        expect(sweeps).toBe(baseline + 1)

        dispose()
      })
    })
  })

  /**
   * A local-only monotonic counter: higher means more recently activated. It
   * orders the MRU views within one client session and never reaches the CRDT —
   * two devices should not fight over which tab was touched last.
   */
  describe('touchMru', () => {
    it('hands out strictly increasing values', () => {
      const m = createTabMetadataStore()
      const first = m.touchMru('a1')
      const second = m.touchMru('a2')
      const third = m.touchMru('a1')
      expect(second).toBeGreaterThan(first)
      expect(third).toBeGreaterThan(second)
    })

    it('writes the value into the plain MRU map without creating a reactive byTabId row', () => {
      const m = createTabMetadataStore()
      const n = m.touchMru('a1')
      expect(m.getMru('a1')).toBe(n)
      expect(m.get('a1')).toBeUndefined()
    })

    it('leaves the row other fields intact', () => {
      const m = createTabMetadataStore()
      m.patch('a1', { title: 'Keep', agentStatus: AgentStatus.ACTIVE })
      m.touchMru('a1')
      expect(m.get('a1')?.title).toBe('Keep')
      expect(m.get('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
    })

    it('counts per store, not globally', () => {
      const a = createTabMetadataStore()
      const b = createTabMetadataStore()
      a.touchMru('x')
      a.touchMru('x')
      expect(b.touchMru('y')).toBe(1)
    })

    // Re-stamping the tab that ALREADY holds the newest value changes no ordering
    // anywhere and must not bump mruVersion or schedule a storage write.
    it('is a no-op when the tab already holds the newest stamp', () => {
      const m = createTabMetadataStore()
      const first = m.touchMru('a1')
      const versionBefore = m.mruVersion()
      expect(m.touchMru('a1'), 'the value it already had').toBe(first)
      expect(m.getMru('a1')).toBe(first)
      expect(m.mruVersion()).toBe(versionBefore)
    })

    it('still advances a tab that is not the newest', () => {
      const m = createTabMetadataStore()
      m.touchMru('a1')
      const other = m.touchMru('a2')
      const back = m.touchMru('a1')
      expect(back).toBeGreaterThan(other)
      expect(m.getMru('a1')!).toBeGreaterThan(m.getMru('a2')!)
    })
  })

  /**
   * MRU is persisted to IndexedDB (`KEY_TAB_MRU`) so a reload restores the
   * prior ordering rather than leaving every tab at zero (which made `mruHead`
   * silently fall back to `tabs[0]`). The store seeds eagerly on construction
   * and writes back on a 500 ms trailing debounce from `touchMru` (flushed
   * immediately on `onBeforeStorageFlush`, `remove`, and `dropTabs`).
   */
  describe('mru persistence', () => {
    it('debounces KEY_TAB_MRU writes by 500 ms on touchMru and flushes immediately on pagehide', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          const m = createTabMetadataStore()
          m.touchMru('a')
          m.touchMru('b')
          // Not written synchronously during tab switches.
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toBeUndefined()
          vi.advanceTimersByTime(499)
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toBeUndefined()
          vi.advanceTimersByTime(1)
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toEqual({ a: 1, b: 2 })

          // Unload flushes a pending debounced write synchronously.
          m.touchMru('c')
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toEqual({ a: 1, b: 2 })
          window.dispatchEvent(new Event('pagehide'))
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toEqual({ a: 1, b: 2, c: 3 })
        }
        finally {
          dispose()
        }
      })
    })

    it('seeds the MRU map and mruCounter from a stored stamp map', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          localStorageSet(KEY_TAB_MRU, { a: 5, b: 8 })
          const m = createTabMetadataStore()
          // Both stamps restored onto the plain MRU map...
          expect(m.getMru('a')).toBe(5)
          expect(m.getMru('b')).toBe(8)
          // ...and the counter resumes above the high-water mark, so the next touch
          // does not collide with a restored stamp.
          expect(m.touchMru('c')).toBe(9)
        }
        finally {
          dispose()
        }
      })
    })

    it('drops a closed tab\'s stamp on remove', () => {
      createRoot((dispose) => {
        try {
          const m = createTabMetadataStore()
          m.touchMru('a')
          m.touchMru('b')
          m.remove('a')
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toEqual({ b: 2 })
        }
        finally {
          dispose()
        }
      })
    })

    it('drops swept tabs\' stamps on dropTabs', () => {
      createRoot((dispose) => {
        try {
          const m = createTabMetadataStore()
          m.touchMru('a')
          m.touchMru('b')
          m.touchMru('c')
          m.dropTabs(new Set(['a', 'c']))
          expect(localStorageGet<Record<string, number>>(KEY_TAB_MRU)).toEqual({ b: 2 })
        }
        finally {
          dispose()
        }
      })
    })

    it('ignores invalid stamps (non-number, non-positive, NaN) in the seed', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          localStorageSet(KEY_TAB_MRU, {
            good: 3,
            bad: 'x' as unknown as number,
            zero: 0,
            neg: -1,
            nan: Number.NaN,
          })
          const m = createTabMetadataStore()
          expect(m.getMru('good')).toBe(3)
          expect(m.getMru('bad')).toBeUndefined()
          expect(m.getMru('zero')).toBeUndefined()
          expect(m.getMru('neg')).toBeUndefined()
          expect(m.getMru('nan')).toBeUndefined()
          // Counter is the max of valid stamps only.
          expect(m.touchMru('next')).toBe(4)
        }
        finally {
          dispose()
        }
      })
    })

    it('does not rewrite storage when the stamp map is unchanged', () => {
      localStorageSet(KEY_TAB_MRU, { a: 1 })
      const mruKey = storedKeyFor(KEY_TAB_MRU)!
      const mruBefore = mirrorEntryForTests(mruKey)!
      const epochBefore = kvWriteEpoch()
      const m = createTabMetadataStore()
      // A non-title metadata patch changes neither `mru` nor cached titles, so nothing writes.
      m.patch('a', { workingDir: '/tmp' })
      expect(kvWriteEpoch(), 'no write for a non-title metadata-only patch').toBe(epochBefore)
      // A title patch persists KEY_TAB_TITLES without touching KEY_TAB_MRU.
      m.patch('a', { title: 'renamed' })
      expect(mirrorEntryForTests(mruKey)).toEqual(mruBefore)
    })

    it('dedupes head-tab touches within an hour and refreshes the TTL after an hour without advancing mru', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          localStorageSet(KEY_TAB_MRU, { a: 1 })
          const m = createTabMetadataStore()
          const key = storedKeyFor(KEY_TAB_MRU)!
          const e1 = mirrorEntryForTests(key)!.e
          const epoch1 = kvWriteEpoch()

          vi.advanceTimersByTime(10_000)
          const stringifySpy = vi.spyOn(JSON, 'stringify')
          try {
            expect(m.touchMru('a')).toBe(1)
            expect(kvWriteEpoch()).toBe(epoch1)
            expect(mirrorEntryForTests(key)!.e).toBe(e1)
            expect(stringifySpy).not.toHaveBeenCalled()
          }
          finally {
            stringifySpy.mockRestore()
          }

          vi.advanceTimersByTime(60 * 60 * 1000 + 1)
          expect(m.touchMru('a')).toBe(1)
          vi.advanceTimersByTime(500)
          expect(kvWriteEpoch()).toBe(epoch1 + 1)
          expect(mirrorEntryForTests(key)!.e).toBeGreaterThan(e1)
        }
        finally {
          dispose()
        }
      })
    })

    it('merges peer KEY_TAB_MRU updates by max stamp while a local debounce is pending and advances mruCounter', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          const m = createTabMetadataStore()
          m.touchMru('a')
          const versionBefore = m.mruVersion()

          // Peer tab writes a higher stamp for `b` while `a` is still debounced locally.
          localStorageSet(KEY_TAB_MRU, { b: 9 })
          deliverStorageChangeForTests(new Set([
            storedKeyFor(KEY_TAB_MRU)!,
          ]))

          // Both sides survive with max monotonic stamps, mruCounter advances past 9,
          // mruVersion bumps, and the merged payload persists because local `a: 1` exceeded peer.
          expect(m.getMru('a')).toBe(1)
          expect(m.getMru('b')).toBe(9)
          expect(m.mruVersion()).toBeGreaterThan(versionBefore)
          expect(localStorageGet(KEY_TAB_MRU)).toEqual({ b: 9, a: 1 })
          expect(m.touchMru('a')).toBe(10)
          vi.advanceTimersByTime(500)
          expect(localStorageGet(KEY_TAB_MRU)).toEqual({ b: 9, a: 10 })
        }
        finally {
          dispose()
        }
      })
    })

    it('merges only locally touched MRU keys on peer sync and cancels pending persist on null storage reset', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          localStorageSet(KEY_TAB_MRU, { stale: 4, keep: 2 })
          const m = createTabMetadataStore()
          expect(m.getMru('stale')).toBe(4)

          // Local tab touches `live` (pending debounce); peer deletes `stale` and updates `keep`.
          m.touchMru('live')
          localStorageSet(KEY_TAB_MRU, { keep: 7 })
          deliverStorageChangeForTests(new Set([
            storedKeyFor(KEY_TAB_MRU)!,
          ]))

          // `live` (locally touched) survives, while `stale` (deleted by peer, untouched locally) is NOT resurrected.
          expect(m.getMru('stale')).toBeUndefined()
          expect(m.getMru('keep')).toBe(7)
          expect(m.getMru('live')).toBe(5)
          expect(localStorageGet(KEY_TAB_MRU)).toEqual({ keep: 7, live: 5 })

          // On authoritative reset (`keys === null`), pending local MRU persist is cancelled instead of resurrected.
          m.touchMru('live')
          localStorageSet(KEY_TAB_MRU, {})
          deliverStorageChangeForTests(null)
          vi.advanceTimersByTime(500)
          expect(m.getMru('live')).toBeUndefined()
          expect(localStorageGet(KEY_TAB_MRU)).toEqual({})
        }
        finally {
          dispose()
        }
      })
    })

    it('cancels a pending MRU debounce timer on account switch so prior-account stamps never leak', () => {
      vi.useFakeTimers()
      const firstAccount = 'mru-account-a' as HubUserId
      const secondAccount = 'mru-account-b' as HubUserId
      setStorageAccountForTests(secondAccount)
      localStorageSet(KEY_TAB_MRU, { bOnly: 7 })
      setStorageAccountForTests(firstAccount)
      createRoot((dispose) => {
        try {
          const m = createTabMetadataStore()
          m.touchMru('aPending')
          // Switch accounts before the 500 ms debounce fires.
          setStorageAccountForTests(secondAccount)
          vi.advanceTimersByTime(1000)
          expect(localStorageGet(KEY_TAB_MRU)).toEqual({ bOnly: 7 })
          expect(m.getMru('aPending')).toBeUndefined()
          expect(m.getMru('bOnly')).toBe(7)
        }
        finally {
          dispose()
        }
      })
    })

    it('cancels a pending MRU debounce timer and unsubscribes before-flush when disposed', () => {
      vi.useFakeTimers()
      const { m, dispose } = createRoot(dispose => ({
        m: createTabMetadataStore(),
        dispose,
      }))
      m.touchMru('disposed')
      dispose()
      window.dispatchEvent(new Event('pagehide'))
      vi.advanceTimersByTime(500)
      expect(localStorageGet(KEY_TAB_MRU)).toBeUndefined()

      // Even if a retained reference schedules another debounce after disposal,
      // pagehide must not flush because onBeforeStorageFlush was unsubscribed.
      m.touchMru('after-dispose')
      window.dispatchEvent(new Event('pagehide'))
      expect(localStorageGet(KEY_TAB_MRU)).toBeUndefined()
      vi.clearAllTimers()
    })

    /**
     * The end-to-end behaviour issue #345 specifies: a reload wipes memory, the new
     * store reconstructs its MRU ordering from what the previous session wrote.
     * Each half is covered above; this pins that they compose — the second store
     * sees the first's stamps, seeds `mruCounter` above them, and a fresh touch
     * wins over every restored one.
     */
    it('survives a simulated reload: store B seeds from store A\'s writes', () => {
      vi.useFakeTimers()
      createRoot((dispose) => {
        try {
          const a = createTabMetadataStore()
          a.touchMru('first')
          a.touchMru('second') // 'second' is the MRU head at handoff
          a.patch('second', { title: 'has metadata too' })
          vi.advanceTimersByTime(500)

          // New store — what a page reload constructs.
          const b = createTabMetadataStore()
          expect(b.getMru('first')).toBe(1)
          expect(b.getMru('second')).toBe(2)
          // Metadata on other fields is NOT carried by KEY_TAB_MRU (it holds stamps
          // only); a separate hydrator repopulates the rest. This pins that contract
          // so a future change that accidentally broadens the blob is caught.
          expect(b.get('second')?.title).toBeUndefined()

          // A fresh touch on 'first' must outrank the restored head.
          expect(b.touchMru('first')).toBeGreaterThan(b.getMru('second')!)
        }
        finally {
          dispose()
        }
      })
    })
  })

  // AGENT and TERMINAL tabs share one flat row keyed by tab id, so the
  // terminal's status has its own field name. A write to a plain `status`
  // would land nowhere the join reads.
  it('keeps agent and terminal status on distinct fields', () => {
    const m = createTabMetadataStore()
    m.patch('a1', { agentStatus: AgentStatus.ACTIVE })
    m.patch('t1', { terminalStatus: TerminalStatus.READY })
    expect(m.get('a1')?.agentStatus).toBe(AgentStatus.ACTIVE)
    expect(m.get('a1')?.terminalStatus).toBeUndefined()
    expect(m.get('t1')?.terminalStatus).toBe(TerminalStatus.READY)
  })
})

// The RAW Hub user id each account-replacement case runs as. The storage
// namespace is the composed account around it, which `setStorageAccountForTests`
// builds; the sweep state uses the raw ID. A test about the mix-up risk passes
// distinct values in the two domains instead (see the composed-account test of
// `useMetadataSweep` above).
const ACCOUNT_A = 'account-a' as HubUserId
const ACCOUNT_B = 'account-b' as HubUserId

describe('createTabMetadataStore account replacement', () => {
  it('reloads the incoming stamps without carrying private fields or live epochs', () => {
    vi.useFakeTimers()
    setStorageAccountForTests(ACCOUNT_B)
    localStorageSet(KEY_TAB_MRU, { shared: 90, b: 80 })
    setStorageAccountForTests(ACCOUNT_A)
    localStorageSet(KEY_TAB_MRU, { shared: 4, a: 3 })
    const { metadata, dispose } = createRoot(dispose => ({
      metadata: createTabMetadataStore(),
      dispose,
    }))
    try {
      metadata.patchLive('shared', {
        title: 'Private A',
        filePath: '/a',
        hydrated: true,
        fileViewMode: 'head',
      }, ['status', 'catalog'])
      setStorageAccountForTests(ACCOUNT_B)
      expect(metadata.getMru('shared')).toBe(90)
      expect(metadata.get('shared')).toBeUndefined()
      expect(metadata.getMru('a')).toBeUndefined()
      expect(metadata.liveStatusEpoch('shared')).toBe(0)
      expect(metadata.liveCatalogEpoch('shared')).toBe(0)
      expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 90, b: 80 })
      metadata.touchMru('b')
      expect(metadata.getMru('b')).toBe(91)
      vi.advanceTimersByTime(500)
      expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 90, b: 91 })
      setStorageAccountForTests(ACCOUNT_A)
      expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 4, a: 3 })
      expect(metadata.getMru('shared')).toBe(4)
    }
    finally { dispose() }
  })

  it('preserves incoming stamps through an empty bootstrap and sweeps them for that owner', async () => {
    setStorageAccountForTests(ACCOUNT_B)
    localStorageSet(KEY_TAB_MRU, { shared: 20, arriving: 10, stale: 5 })
    setStorageAccountForTests(ACCOUNT_A)
    await createRoot(async (dispose) => {
      try {
        const metadata = createTabMetadataStore()
        const [state, setState] = createSignal<unknown>({
          userId: ACCOUNT_A,
          tabs: { shared: {} },
        })
        const [bootstrapped, setBootstrapped] = createSignal(true)
        useMetadataSweep(() => state() as never, metadata, { isBootstrapped: bootstrapped })
        await flush()
        batch(() => {
          setBootstrapped(false)
          setStorageAccountForTests(ACCOUNT_B)
          setState(null)
        })
        await flush()
        setState({ userId: ACCOUNT_B, tabs: {} })
        await flush()
        expect(metadata.getMru('arriving')).toBe(10)
        batch(() => {
          setState({
            userId: ACCOUNT_B,
            tabs: { shared: {}, arriving: {} },
          })
          setBootstrapped(true)
        })
        await flush()
        expect(metadata.getMru('stale')).toBeUndefined()
        expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 20, arriving: 10 })
      }
      finally { dispose() }
    })
  })

  it('stops observing storage when its owner is disposed', () => {
    setStorageAccountForTests(ACCOUNT_A)
    const { metadata, dispose } = createRoot(dispose => ({
      metadata: createTabMetadataStore(),
      dispose,
    }))
    metadata.patch('a', { title: 'retained snapshot' })
    dispose()
    setStorageAccountForTests(ACCOUNT_B)
    expect(metadata.get('a')?.title).toBe('retained snapshot')
  })
})

describe('useMetadataSweep account reset generation', () => {
  it('preserves restored stamps through a batched return to the original account', async () => {
    setStorageAccountForTests(ACCOUNT_A)
    localStorageSet(KEY_TAB_MRU, { shared: 20, arriving: 10 })
    await createRoot(async (dispose) => {
      try {
        const metadata = createTabMetadataStore()
        const [state, setState] = createSignal<unknown>({
          userId: ACCOUNT_A,
          tabs: { shared: {}, arriving: {} },
        })
        const [bootstrapped, setBootstrapped] = createSignal(true)
        useMetadataSweep(() => state() as never, metadata, { isBootstrapped: bootstrapped })
        await flush()
        batch(() => {
          setBootstrapped(false)
          setStorageAccountForTests(ACCOUNT_B)
          setStorageAccountForTests(ACCOUNT_A)
          setState({ userId: ACCOUNT_A, tabs: {} })
        })
        await flush()
        expect(metadata.getMru('arriving')).toBe(10)
        expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 20, arriving: 10 })
        batch(() => {
          setState({
            userId: ACCOUNT_A,
            tabs: { shared: {} },
          })
          setBootstrapped(true)
        })
        await flush()
        expect(metadata.getMru('arriving')).toBeUndefined()
        expect(localStorageGet(KEY_TAB_MRU)).toEqual({ shared: 20 })
      }
      finally { dispose() }
    })
  })
})
describe('recordTabAttentionEvent', () => {
  it('never downgrades higher-severity events and deduplicates repeated activity timestamps', () => {
    const metadata = createTabMetadataStore()
    recordTabAttentionEvent(metadata, 't1', { kind: 'activity', at: 10 })
    recordTabAttentionEvent(metadata, 't1', { kind: 'activity', at: 20 })
    expect(metadata.get('t1')?.attentionEvent).toEqual({ kind: 'activity', at: 10 })

    recordTabAttentionEvent(metadata, 't1', { kind: 'exit', at: 30, exitCode: 1 })
    expect(metadata.get('t1')?.attentionEvent).toEqual({ kind: 'exit', at: 30, exitCode: 1 })

    recordTabAttentionEvent(metadata, 't1', { kind: 'completed', at: 40 })
    expect(metadata.get('t1')?.attentionEvent).toEqual({ kind: 'exit', at: 30, exitCode: 1 })

    recordTabAttentionEvent(metadata, 't1', { kind: 'input', at: 50 })
    expect(metadata.get('t1')?.attentionEvent).toEqual({ kind: 'input', at: 50 })

    recordTabAttentionEvent(metadata, 't1', { kind: 'error', at: 60 })
    expect(metadata.get('t1')?.attentionEvent).toEqual({ kind: 'input', at: 50 })
  })
})

describe('tabPayloadMetadata', () => {
  it('maps the browser fields and marks the tab hydrated', () => {
    expect(tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'http://localhost:5173/',
      title: '',
      ownerTabId: 'agent-1',
      boundAgentId: 'agent-2',
      networkWorkerId: 'w-route',
    })).toEqual({
      hydrated: true,
      workingDir: '/repo',
      browserUrl: 'http://localhost:5173/',
      browserTitle: '',
      browserOwnerTabId: 'agent-1',
      browserBoundAgentId: 'agent-2',
      browserNetworkWorkerId: 'w-route',
    })
  })

  it('keeps newer browser metadata when a stale payload arrives', () => {
    const store = createTabMetadataStore()
    const initial = {
      kind: 'browser',
      workingDir: '/repo',
      url: 'http://localhost:5173/',
      title: 'Home',
      ownerTabId: '',
      boundAgentId: 'old-agent',
      networkWorkerId: '',
    } as const
    const live = tabPayloadMetadata({
      ...initial,
      url: 'http://localhost:5173/settings',
      title: 'Settings',
      boundAgentId: '',
      revision: 2n,
    })
    const older = tabPayloadMetadata({ ...initial, revision: 1n })
    store.patchPayload('b1', live)
    store.patchPayload('b1', older)
    expect(store.get('b1')).toMatchObject({
      browserUrl: 'http://localhost:5173/settings',
      browserTitle: 'Settings',
      browserBoundAgentId: '',
      browserPayloadRevision: 2n,
    })
  })

  it('does not drop unrelated fields in generic patch when browserUrl is passed without browserPayloadRevision', () => {
    const store = createTabMetadataStore()
    store.patch('b1', tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'http://localhost:5173/',
      title: 'Home',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: '',
      revision: 3n,
    }))
    store.patch('b1', {
      browserUrl: 'http://localhost:5173/override',
      title: 'Custom Title',
      browserBoundAgentId: 'agent-9',
    })
    expect(store.get('b1')).toMatchObject({
      browserUrl: 'http://localhost:5173/override',
      title: 'Custom Title',
      browserBoundAgentId: 'agent-9',
    })
  })

  // The worker publishes the whole browser payload on every change, so an
  // empty binding is the user's unbind, and it must reach the row. A FILE
  // payload's empty field means "no opinion" instead; see the next case.
  it('clears a browser binding that the next payload no longer states', () => {
    const m = createTabMetadataStore()
    m.patch('b1', tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'about:blank',
      title: '',
      ownerTabId: '',
      boundAgentId: 'agent-2',
      networkWorkerId: 'w-route',
    }))
    m.patch('b1', tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'about:blank',
      title: '',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: '',
    }))
    expect(m.get('b1')).toMatchObject({ browserBoundAgentId: '', browserNetworkWorkerId: '' })
  })

  // Each browser field keeps its `''`: an empty owner says that a user opened
  // the tab, and an empty binding says that no agent is bound. Only the
  // shared working directory still maps `''` to absence.
  it('keeps every empty browser field as an empty string, not as absence', () => {
    expect(tabPayloadMetadata({
      kind: 'browser',
      workingDir: '',
      url: '',
      title: '',
      ownerTabId: '',
      boundAgentId: '',
      networkWorkerId: '',
    })).toEqual({
      hydrated: true,
      browserUrl: '',
      browserTitle: '',
      browserOwnerTabId: '',
      browserBoundAgentId: '',
      browserNetworkWorkerId: '',
    })
  })

  // The worker rewrites the payload when the active page navigates, so a
  // second payload must move the URL on.
  it('replaces the browser URL with the next payload\'s', () => {
    const m = createTabMetadataStore()
    m.patch('b1', tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'http://localhost:5173/',
      title: '',
      ownerTabId: 'agent-1',
      boundAgentId: '',
      networkWorkerId: '',
    }))
    m.patch('b1', tabPayloadMetadata({
      kind: 'browser',
      workingDir: '/repo',
      url: 'http://localhost:5173/settings',
      title: 'Settings',
      ownerTabId: 'agent-1',
      boundAgentId: '',
      networkWorkerId: '',
    }))
    expect(m.get('b1')).toMatchObject({
      browserUrl: 'http://localhost:5173/settings',
      browserTitle: 'Settings',
      browserOwnerTabId: 'agent-1',
      browserBoundAgentId: '',
      workingDir: '/repo',
    })
  })

  it('leaves a known file path in place when a file payload states none', () => {
    const m = createTabMetadataStore()
    m.patch('f1', tabPayloadMetadata({ kind: 'file', workingDir: '/repo', filePath: '/repo/a.ts' }))
    m.patch('f1', tabPayloadMetadata({ kind: 'file', workingDir: '', filePath: '' }))
    expect(m.get('f1')).toMatchObject({ filePath: '/repo/a.ts', workingDir: '/repo' })
  })

  describe('for an artifact payload', () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'tabId', value: 'viewer' },
      },
    })

    it('maps the details that the Worker sent, and an empty origin as the answer', () => {
      expect(tabPayloadMetadata({
        kind: 'artifact',
        workingDir: '',
        address,
        details: create(ArtifactTabDetailsSchema, { title: 'Rollout plan', ordinal: 2n }),
      })).toEqual({
        hydrated: true,
        artifactAddress: address,
        title: 'Rollout plan',
        artifactRevisionOrdinal: 2n,
        artifactOriginAgentId: '',
      })
    })

    it('says nothing about the title when the details are absent', () => {
      const m = createTabMetadataStore()
      m.patch('viewer', { title: 'Rollout plan' })
      m.patchPayload('viewer', tabPayloadMetadata({ kind: 'artifact', workingDir: '', address }))
      expect(m.get('viewer')).toEqual({ hydrated: true, artifactAddress: address, title: 'Rollout plan' })
    })
  })

  it('maps an artifact group payload to its address and to what the Worker says about it', () => {
    const address = create(ArtifactGroupAddressSchema, { ref: { groupId: 'g1' }, source: { reference: { case: 'tabId', value: 'viewer' } } })
    expect(tabPayloadMetadata({
      kind: 'artifactGroup',
      workingDir: '',
      address,
      details: create(ArtifactGroupTabDetailsSchema, { title: 'Checkout', originAgentId: 'agent-1' }),
    })).toEqual({ hydrated: true, artifactGroupAddress: address, title: 'Checkout', artifactOriginAgentId: 'agent-1' })

    const m = createTabMetadataStore()
    m.patch('viewer', { title: 'Checkout' })
    m.patchPayload('viewer', tabPayloadMetadata({ kind: 'artifactGroup', workingDir: '', address }))
    expect(m.get('viewer')).toEqual({ hydrated: true, artifactGroupAddress: address, title: 'Checkout' })
  })

  it('maps an image payload to its reference and its title', () => {
    expect(tabPayloadMetadata({
      kind: 'image',
      workingDir: '',
      agentId: 'a1',
      seq: 7n,
      imageIndex: 2,
      title: 'Read',
    })).toEqual({
      hydrated: true,
      title: 'Read',
      imageAgentId: 'a1',
      imageSeq: 7n,
      imageIndex: 2,
    })
  })

  describe('cached tab titles (KEY_TAB_TITLES)', () => {
    it('persists derived titles per account, seeds them synchronously, and never pollutes live metadata', () => {
      setStorageAccountForTests('user-1')
      const m1 = createTabMetadataStore()
      m1.patch('agent-1', { title: 'Refactor auth', hydrated: true })
      m1.patch('term-1', { ptyTitle: 'vim main.go', hydrated: true })
      m1.patch('file-1', { filePath: '/repo/src/app.ts', hydrated: true })
      m1.patch('browser-1', { browserTitle: 'LeapMux Docs', browserUrl: 'https://leapmux.dev', hydrated: true })

      expect(localStorageGet<Record<string, string>>(KEY_TAB_TITLES)).toEqual({
        'agent-1': 'Refactor auth',
        'term-1': 'vim main.go',
        'file-1': 'app.ts',
        'browser-1': 'LeapMux Docs',
      })

      // A fresh store hydrates cached titles synchronously without writing into `title` or bumping `titleEpoch`.
      const reloaded = createTabMetadataStore()
      expect(reloaded.getCachedTitle('agent-1')).toBe('Refactor auth')
      expect(reloaded.getCachedTitle('term-1')).toBe('vim main.go')
      expect(reloaded.getCachedTitle('file-1')).toBe('app.ts')
      expect(reloaded.getCachedTitle('browser-1')).toBe('LeapMux Docs')
      expect(reloaded.get('term-1')?.title).toBeUndefined()
      expect(reloaded.titleEpoch('agent-1')).toBe(0)

      // Account switch isolates cached titles by user ID.
      setStorageAccountForTests('user-2')
      expect(reloaded.getCachedTitle('agent-1')).toBeUndefined()
      reloaded.patch('agent-2', { title: 'User 2 Agent' })
      expect(localStorageGet<Record<string, string>>(KEY_TAB_TITLES)).toEqual({
        'agent-2': 'User 2 Agent',
      })

      setStorageAccountForTests('user-1')
      expect(reloaded.getCachedTitle('agent-1')).toBe('Refactor auth')
    })

    it('defers browser title clears with other snapshot changes and ignores stale revisions', () => {
      const metadata = createTabMetadataStore()
      metadata.patchPayload('b', { browserTitle: 'Docs', browserUrl: 'https://example.com', browserPayloadRevision: 1n })
      metadata.patchPayload('b', {
        browserTitle: '',
        browserUrl: 'about:blank',
        browserPayloadRevision: 2n,
        hydrated: true,
      }, { deferTitlePersist: true })
      metadata.patchPayload('b', { browserUrl: 'https://stale.example.com', browserPayloadRevision: 1n })
      expect(metadata.getCachedTitle('b')).toBeUndefined()
      expect(localStorageGet(KEY_TAB_TITLES)).toEqual({ b: 'Docs' })
      metadata.flushCachedTitles()
      expect(localStorageHas(KEY_TAB_TITLES)).toBe(false)
    })

    it('clears cached title when a hydrated browser tab resets to about:blank and prunes on remove/dropTabs', () => {
      const m = createTabMetadataStore()
      m.patch('b1', { browserTitle: 'Docs', browserUrl: 'https://example.com', hydrated: true })
      m.patch('a1', { title: 'Agent One', hydrated: true })
      expect(localStorageGet<Record<string, string>>(KEY_TAB_TITLES)).toEqual({
        b1: 'Docs',
        a1: 'Agent One',
      })

      m.patch('b1', { browserTitle: '', browserUrl: 'about:blank', hydrated: true })
      expect(m.getCachedTitle('b1')).toBeUndefined()
      expect(localStorageGet<Record<string, string>>(KEY_TAB_TITLES)).toEqual({
        a1: 'Agent One',
      })

      m.dropTabs(new Set(['a1']))
      expect(m.getCachedTitle('a1')).toBeUndefined()
      expect(localStorageHas(KEY_TAB_TITLES)).toBe(false)
    })

    it('caches browser URL host fallback when browserTitle is empty and removes entry on remove()', () => {
      const m = createTabMetadataStore()
      m.patch('b-host', { browserUrl: 'https://docs.example.com:8443/guide', hydrated: true })
      expect(m.getCachedTitle('b-host')).toBe('docs.example.com:8443')

      m.patch('b-host', { browserTitle: 'Guide Title', hydrated: true })
      expect(m.getCachedTitle('b-host')).toBe('Guide Title')

      m.remove('b-host')
      expect(m.getCachedTitle('b-host')).toBeUndefined()
      expect(localStorageHas(KEY_TAB_TITLES)).toBe(false)
    })

    it('preserves cached title on empty non-browser hydration and ignores prototype keys', () => {
      setStorageAccountForTests('user-artifact-hydrate')
      localStorageSet(KEY_TAB_TITLES, { 'art-1': 'Saved Report' })
      const m = createTabMetadataStore()

      // Background Artifact / Terminal hydration with no title must not wipe KEY_TAB_TITLES.
      m.patch('art-1', { hydrated: true })
      expect(m.getCachedTitle('art-1')).toBe('Saved Report')
      expect(localStorageGet<Record<string, string>>(KEY_TAB_TITLES)).toEqual({
        'art-1': 'Saved Report',
      })

      expect(m.getCachedTitle('toString')).toBeUndefined()
      expect(m.getCachedTitle('constructor')).toBeUndefined()
    })
  })

  describe('worker-scoped state levels and reconciliation', () => {
    it('hydrates all 43 AgentStateLevel fields before Hub placement', () => {
      const m = createTabMetadataStore()
      const goal = create(AgentGoalSnapshotSchema, {
        goal: { objective: 'Ship M1-24' },
      })
      const startupPrompt = create(AgentStartupPromptSchema, { title: 'Confirm trust' })
      const preset = create(PermissionPresetSchema, {
        kind: PermissionPresetKind.SMART,
        options: { mode: 'smart' },
      })
      const level = create(AgentStateLevelSchema, {
        agentId: 'a-full',
        provider: AgentProvider.CLAUDE_CODE,
        status: AgentStatus.ACTIVE,
        publishedActivityState: AgentActivityState.WORKING,
        settleSeq: 7n,
        lastSettleCause: AgentSettleCause.TURN_ENDED,
        lastSettleToolUses: 4,
        title: 'Full Agent',
        titleAutoGenerated: true,
        workingDir: '/repo',
        gitToplevel: '/repo',
        agentSessionId: 'sess-1',
        parentAgentId: 'parent-1',
        spawnedByAgentId: 'spawner-1',
        startupError: '',
        startupMessage: 'Starting Claude...',
        startupPrompt,
        spawnSpanId: 'span-1',
        acceptsMessages: true,
        acceptsInterrupt: true,
        rootAgentId: 'root-1',
        queuedInputDispatch: QueuedInputDispatch.STEER,
        providerChildKey: 'child-key',
        forkedFromAgentId: 'fork-src',
        supportsFork: true,
        backgroundTaskStatus: BackgroundTaskStatus.RUNNING,
        resumeHandle: 'resume-1',
        permissionPresets: [preset],
        pendingPermissionPreset: PermissionPresetKind.BYPASS,
        scratchId: 'scratch-1',
        additionalDirs: ['/extra-a', '/extra-b'],
        roleId: 'on-call',
        withoutWorkspaceMemory: true,
        createdAt: '2026-01-01T00:00:00Z',
        messageSeqHwm: 99n,
        readSeq: 80n,
        readAtMs: 1700000000n,
        goal,
        todoTotal: 5,
        todoCompleted: 3,
        bgTaskTotal: 2,
        bgTaskActive: 1,
        planFilePath: '/repo/plan.md',
        planTitle: 'Sync Plan',
        workspaceArchived: true,
      })

      m.applyAgentStateLevel('w1', level)

      const flat = m.get('a-full')
      expect(flat).toBeDefined()
      for (const row of [flat!]) {
        expect(row).toMatchObject({
          hydrated: true,
          agentProvider: AgentProvider.CLAUDE_CODE,
          agentStatus: AgentStatus.ACTIVE,
          publishedActivityState: AgentActivityState.WORKING,
          settleSeq: 7n,
          lastSettleCause: AgentSettleCause.TURN_ENDED,
          lastSettleToolUses: 4,
          title: 'Full Agent',
          titleAutoGenerated: true,
          workingDir: '/repo',
          gitToplevel: '/repo',
          agentSessionId: 'sess-1',
          parentAgentId: 'parent-1',
          spawnedByAgentId: 'spawner-1',
          startupError: '',
          startupMessage: 'Starting Claude...',
          spawnSpanId: 'span-1',
          acceptsMessages: true,
          acceptsInterrupt: true,
          rootAgentId: 'root-1',
          queuedInputDispatch: QueuedInputDispatch.STEER,
          providerChildKey: 'child-key',
          forkedFromAgentId: 'fork-src',
          supportsFork: true,
          backgroundTaskStatus: BackgroundTaskStatus.RUNNING,
          resumeHandle: 'resume-1',
          pendingPermissionPreset: PermissionPresetKind.BYPASS,
          scratchId: 'scratch-1',
          additionalDirs: ['/extra-a', '/extra-b'],
          roleId: 'on-call',
          withoutWorkspaceMemory: true,
          createdAt: '2026-01-01T00:00:00Z',
          messageSeqHwm: 99n,
          readSeq: 80n,
          readAtMs: 1700000000n,
          todoTotal: 5,
          todoCompleted: 3,
          bgTaskTotal: 2,
          bgTaskActive: 1,
          planFilePath: '/repo/plan.md',
          planTitle: 'Sync Plan',
          workspaceArchived: true,
        })
        expect(row.goal?.goal?.objective).toBe('Ship M1-24')
        expect(row.startupPrompt?.title).toBe('Confirm trust')
        expect(row.permissionPresets).toHaveLength(1)
      }

      // Equal goal protobuf message preserves reference identity on repeated pushes.
      const prevGoalRef = unwrap(m.get('a-full')!).goal
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, {
        ...level,
        goal: create(AgentGoalSnapshotSchema, {
          goal: { objective: 'Ship M1-24' },
        }),
      }))
      expect(unwrap(m.get('a-full')!).goal).toBe(prevGoalRef)

      // Input queue revision updates independently.
      m.applyAgentInputQueueRevision('w1', 'a-full', 12n)
      expect(m.get('a-full')?.inputQueueRevision).toBe(12n)
    })

    it('hydrates all 16 TerminalStateLevel fields and supports skipStatus for FULL-watched exits', () => {
      const m = createTabMetadataStore()
      const progress = create(TerminalProgressSchema, { state: TerminalProgress_State.NORMAL, percent: 55 })
      const level = create(TerminalStateLevelSchema, {
        terminalId: 't-full',
        isQuake: false,
        status: TerminalStatus.READY,
        exitCode: 0,
        title: 'Shell',
        ptyTitle: 'zsh',
        workingDir: '/repo/sub',
        shellStartDir: '/repo',
        gitToplevel: '/repo',
        shell: '/bin/zsh',
        startupError: '',
        startupMessage: '',
        shellInstanceId: 'inst-1',
        progress,
        generation: 3n,
        workspaceArchived: false,
      })
      m.applyTerminalStateLevel('w1', level)

      expect(m.get('t-full')).toMatchObject({
        hydrated: true,
        isQuake: false,
        terminalStatus: TerminalStatus.READY,
        exitCode: 0,
        title: 'Shell',
        ptyTitle: 'zsh',
        workingDir: '/repo/sub',
        shellStartDir: '/repo',
        gitToplevel: '/repo',
        shell: '/bin/zsh',
        shellInstanceId: 'inst-1',
        progressState: TerminalProgress_State.NORMAL,
        progressPercent: 55,
        terminalGeneration: 3n,
        workspaceArchived: false,
      })

      // Deferring EXITED status for a FULL-watched terminal updates other fields without overwriting status.
      m.applyTerminalStateLevel('w1', create(TerminalStateLevelSchema, {
        ...level,
        status: TerminalStatus.EXITED,
        exitCode: 137,
        title: 'Shell Updated',
      }), { skipStatus: true })
      expect(m.get('t-full')?.terminalStatus).toBe(TerminalStatus.READY)
      expect(m.get('t-full')?.title).toBe('Shell Updated')
      expect(m.get('t-full')?.shellInstanceId).toBe('')
      expect(m.get('t-full')?.exitCode).toBe(137)

      // Applying EXITED for a background terminal sets EXITED and contentReady immediately.
      m.applyTerminalStateLevel('w1', create(TerminalStateLevelSchema, {
        ...level,
        status: TerminalStatus.EXITED,
        exitCode: 137,
      }))
      expect(m.get('t-full')?.terminalStatus).toBe(TerminalStatus.EXITED)
      expect(m.get('t-full')?.contentReady).toBe(true)
    })

    it('isolates same tabId across different workers and reconciles removed tabs and cleared tab_attention on bootstrap', () => {
      const m = createTabMetadataStore()
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'a1', title: 'W1 A1' }))
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'a-gone', title: 'Gone Agent' }))
      m.applyTerminalStateLevel('w1', create(TerminalStateLevelSchema, { terminalId: 't-gone', title: 'Gone Term' }))
      m.applyTabAttentionState('w1', create(TabAttentionStateSchema, {
        tab: { tabType: TabType.AGENT, tabId: 'a1' },
        attentionSeq: 5n,
        ackSeq: 2n,
        kind: ProtoTabAttentionKind.COMPLETED,
        exitCode: 0,
        occurredAtMs: 9999n,
      }))
      // Different worker's tab does not collide with w1's reconciliation.
      m.applyAgentStateLevel('w2', create(AgentStateLevelSchema, { agentId: 'a2', title: 'W2 A2' }))
      expect(m.get('a1')?.title).toBe('W1 A1')
      expect(m.get('a2')?.title).toBe('W2 A2')

      expect(m.get('a1')).toMatchObject({
        attentionSeq: 5n,
        ackSeq: 2n,
        attentionKind: ProtoTabAttentionKind.COMPLETED,
        attentionExitCode: 0,
        attentionOccurredAtMs: 9999n,
      })

      // Bootstrap on w1 sees a1 still alive, but a-gone, t-gone, and a1's attention row are gone.
      const res = m.reconcileWorkerSnapshot(
        'w1',
        new Set(['a1']),
        new Set(),
        new Set(),
      )
      expect(res.removedAgentIds).toEqual(['a-gone'])
      expect(res.removedTerminalIds).toEqual(['t-gone'])
      expect(res.clearedAttentionKeys).toEqual([
        tabAttentionKey(TabType.AGENT, 'a1'),
      ])
      expect(m.get('a-gone')).toBeUndefined()
      expect(m.get('t-gone')).toBeUndefined()
      // Surviving a1 keeps its agent metadata while its cleared tab_attention row resets to 0.
      expect(m.get('a1')).toMatchObject({
        title: 'W1 A1',
        attentionSeq: 0n,
        ackSeq: 0n,
        attentionKind: ProtoTabAttentionKind.UNSPECIFIED,
        attentionExitCode: null,
        attentionOccurredAtMs: 0n,
      })
      // w2's data is completely untouched by w1's reconciliation.
      expect(m.get('a2')?.title).toBe('W2 A2')

      // Removing a1 on w1 deletes a1 without affecting w2's tab.
      m.removeAgentState('w1', 'a1')
      expect(m.get('a1')).toBeUndefined()
      expect(m.get('a2')?.title).toBe('W2 A2')
    })

    it('hydrates optionValues from AgentStateLevel and preserves pending optimistic axes', () => {
      const m = createTabMetadataStore()
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, {
        agentId: 'a-opts',
        title: 'Off-screen Agent',
        optionValues: { model: 'claude-opus-4-6', effort: 'high', emptyIgnored: '' },
      }))
      expect(m.get('a-opts')?.optionValues).toEqual({
        model: 'claude-opus-4-6',
        effort: 'high',
      })

      // Optimistic local edit sets model to sonnet; while pending, stale server level must not overwrite model.
      m.patch('a-opts', {
        optionValues: { model: 'claude-sonnet-4-6', effort: 'high' },
      })
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, {
        agentId: 'a-opts',
        title: 'Off-screen Agent',
        optionValues: { model: 'claude-opus-4-6', effort: 'medium' },
      }), {
        pendingAxes: new Set(['model']),
      })
      expect(m.get('a-opts')?.optionValues).toEqual({
        model: 'claude-sonnet-4-6',
        effort: 'medium',
      })
    })
  })
})

describe('the members of an agent', () => {
  /** The members of both messages that a tab does not take from the state of the agent, each with its reason. */
  const NOT_ON_THE_TAB: Record<string, string> = {
    agentId: 'It is the key of the tab.',
  }
  /** The members whose name differs on the tab. */
  const RENAMED: Record<string, string> = {
    provider: 'agentProvider',
    status: 'agentStatus',
  }

  it('reach the tab from each state of the agent when AgentInfo has them too', () => {
    const inInfo = new Set(AgentInfoSchema.fields.map(field => field.localName))
    const shared = AgentStateLevelSchema.fields.map(field => field.localName).filter(name => inInfo.has(name) && !(name in NOT_ON_THE_TAB))
    expect(shared).toContain('roleId')
    expect(shared).toContain('withoutWorkspaceMemory')
    expect(shared).toContain('quietTurnEnd')
    const fields = agentStateLevelMetadata(create(AgentStateLevelSchema, { provider: AgentProvider.CODEX, status: AgentStatus.ACTIVE }))
    expect(shared.filter(name => !((RENAMED[name] ?? name) in fields))).toEqual([])
  })

  it('follow an input of the user to a quiet run', () => {
    const m = createTabMetadataStore()
    for (const quietTurnEnd of [true, false]) {
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'a1', quietTurnEnd }))
      expect(m.get('a1')?.quietTurnEnd).toBe(quietTurnEnd)
    }
  })

  it('follow a change of the role on another device', () => {
    const m = createTabMetadataStore()
    for (const roleId of ['on-call', 'reviewer', '']) {
      m.applyAgentStateLevel('w1', create(AgentStateLevelSchema, { agentId: 'a1', roleId, withoutWorkspaceMemory: roleId === 'reviewer' }))
      expect(m.get('a1')).toMatchObject({ roleId, withoutWorkspaceMemory: roleId === 'reviewer' })
    }
  })
})

it('tracks and clears the current todo and in-progress count from Worker state', () => {
  createRoot((dispose) => {
    const metadata = createTabMetadataStore()
    metadata.applyAgentStateLevel('worker', create(AgentStateLevelSchema, {
      agentId: 'agent',
      todoInProgress: 2,
      todoCurrent: 'Verify the replacement',
    }))
    expect(metadata.get('agent')).toMatchObject({ todoInProgress: 2, todoCurrent: 'Verify the replacement' })
    metadata.applyAgentStateLevel('worker', create(AgentStateLevelSchema, {
      agentId: 'agent',
      todoInProgress: 0,
      todoCurrent: '',
    }))
    expect(metadata.get('agent')).toMatchObject({ todoInProgress: 0, todoCurrent: '' })
    dispose()
  })
})
