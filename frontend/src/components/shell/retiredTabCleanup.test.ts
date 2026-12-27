import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { getAttachments, setAttachments } from '~/components/chat/attachments'
import { queueEditDraftKey } from '~/components/chat/composer/draftIdentity'
import { getScheduleDraft, setScheduleDraft } from '~/components/chat/composer/scheduleDrafts'
import { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { AgentStateLevelSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { getLayoutBridge } from '~/lib/layout'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createControlStore } from '~/stores/control.store'
import { useMetadataSweep } from '~/stores/tabMetadata.store'
import { flush } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { testControlRequest } from '~/test-support/controlRequests'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { forgetRetiredAgents } from './retiredTabCleanup'

const WS = 'ws-1'

/**
 * Mount the metadata sweep as the shell wires it, with the tabs `root`, `child`,
 * and `other`. The Worker reports all three agents, and `child` is a subagent of
 * `root`. Each agent has files, a schedule draft, an activity, and a request.
 */
function mountSweep() {
  const harness = installTestLayoutBridge({ workspaceId: WS })
  const tabs = createTestTabStores(WS)
  const publisher = createCanonicalTabPublisher(harness)
  const controlStore = createControlStore()
  const agentActivityStore = createAgentActivityStore()
  const chatStore = { forgetAgent: vi.fn() }
  const agentInputQueueStore = { clearAgent: vi.fn() }
  const releaseAgentComposerActionState = vi.fn()
  useMetadataSweep(() => getLayoutBridge()?.speculativeState() ?? null, tabs.metadata, {
    isBootstrapped: () => true,
    onRetire: (retired, ended) => forgetRetiredAgents({
      agentActivityStore,
      agentInputQueueStore: agentInputQueueStore as never,
      chatStore: chatStore as never,
      controlStore,
      releaseAgentComposerActionState,
    }, retired, ended),
  })

  for (const id of ['root', 'child', 'other']) {
    publisher.publish(TabType.AGENT, id, { workerId: 'w-1' })
    tabs.metadata.applyAgentStateLevel('w-1', create(AgentStateLevelSchema, {
      agentId: id,
      title: id,
      ...(id === 'child' ? { parentAgentId: 'root' } : {}),
    }))
    setAttachments(id, [testAttachment({ filename: `${id}.txt` })])
    setAttachments(queueEditDraftKey(id, 'item-1'), [testAttachment({ filename: `${id}-edit.txt` })])
    setScheduleDraft(id, '1h')
    agentActivityStore.seedPublished(id, AgentActivityState.WORKING)
    controlStore.addRequest(id, testControlRequest({ requestId: `r-${id}`, agentId: id }))
  }

  /** What this client still holds for one agent. */
  const held = (id: string) => ({
    files: getAttachments(id).map(file => file.filename),
    editFiles: getAttachments(queueEditDraftKey(id, 'item-1')).map(file => file.filename),
    schedule: getScheduleDraft(id),
    activity: agentActivityStore.publishedStateIfKnown(id),
    requests: controlStore.getRequests(id).map(request => request.requestId),
  })
  const everything = (id: string) => ({
    files: [`${id}.txt`],
    editFiles: [`${id}-edit.txt`],
    schedule: '1h',
    activity: AgentActivityState.WORKING,
    requests: [`r-${id}`],
  })
  const nothing = { files: [], editFiles: [], schedule: undefined, activity: undefined, requests: [] }

  return {
    ...tabs,
    publisher,
    chatStore,
    agentInputQueueStore,
    releaseAgentComposerActionState,
    held,
    everything,
    nothing,
  }
}

// The Hub removes the tab in each test, as after a close in another window. No
// operation of this client runs.
describe('forgetRetiredAgents through the metadata sweep', () => {
  it('forgets everything of an agent whose tab leaves, and nothing of another agent', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSweep()
        await flush()
        expect(s.held('root')).toEqual(s.everything('root'))

        s.publisher.remove('root')
        await flush()

        expect(s.held('root')).toEqual(s.nothing)
        expect(s.held('other')).toEqual(s.everything('other'))
        for (const forget of [s.chatStore.forgetAgent, s.agentInputQueueStore.clearAgent, s.releaseAgentComposerActionState])
          expect(forget.mock.calls).toEqual([['root']])
      }
      finally {
        dispose()
      }
    })
  })

  it('keeps what the Worker reports of a subagent whose tab leaves', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSweep()
        await flush()

        s.publisher.remove('child')
        await flush()

        expect(s.held('child')).toEqual({ ...s.everything('child'), files: [], editFiles: [] })
        for (const forget of [s.chatStore.forgetAgent, s.agentInputQueueStore.clearAgent, s.releaseAgentComposerActionState])
          expect(forget.mock.calls).toEqual([['child']])
      }
      finally {
        dispose()
      }
    })
  })

  it('forgets everything of a subagent that its Worker no longer reports', async () => {
    await createRoot(async (dispose) => {
      try {
        const s = mountSweep()
        await flush()

        s.metadata.removeAgentState('w-1', 'child')
        s.publisher.remove('child')
        await flush()

        expect(s.held('child')).toEqual(s.nothing)
      }
      finally {
        dispose()
      }
    })
  })
})
