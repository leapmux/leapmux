import type { SideChatWatchHandlers } from '~/api/workerRpc'
import type { SideChatAgent } from '~/components/shell/sideChatTarget'
import type { AgentChatMessage, AvailableAgentProvider, SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createAvailableProvidersStore } from '~/hooks/useAvailableProviders'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { vi } from 'vitest'
import { AgentProvider, AvailableAgentProviderSchema, SideChatEventSchema, SideChatSchema, SideChatSourceKind, SideChatSourceSchema, SideChatTurnSchema, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { createSideChatsStore } from '~/stores/sideChats.store'
import { deferred, flush } from '~/test-support/async'

/** A selection that no anchor describes. */
export const selectionSource = create(SideChatSourceSchema, {
  subject: { case: 'unanchored', value: { kind: SideChatSourceKind.SELECTION, label: 'a.go' } },
  workerId: 'worker',
  excerpt: 'selected',
})
export const sideChatAgent: SideChatAgent = {
  agentId: 'agent',
  workerId: 'worker',
  title: 'Planner',
  agentProvider: AgentProvider.CLAUDE_CODE,
  branchLabel: 'main',
  workingDir: '/repo',
  isBusy: false,
  answers: true,
  settings: { provider: AgentProvider.CLAUDE_CODE, options: { model: 'opus', effort: 'high' } },
}
export const refusedError = new ChannelError('rpc', 'This side chat is still answering.', { code: Code.FailedPrecondition })
export const lostError = new ChannelError('transport', 'The connection dropped.')
export const deletedError = new ChannelError('stream', 'side chat not found', { code: Code.NotFound })

export interface TestSideChatTurn {
  id: string
  question?: string
  answer?: string
  failure?: string
  state?: SideChatTurnState
  agentId?: string
  agentProvider?: AgentProvider
  options?: Record<string, string>
  model?: string
  stepCount?: number
  stepsTruncated?: boolean
}

export function sideChatStep(turnId: string, message: AgentChatMessage) {
  return create(SideChatEventSchema, { event: { case: 'step', value: { turnId, message } } })
}

/** A provider of a Worker. `models` gives the effort levels of each model. */
export function sideChatProvider(provider: AgentProvider, models: Record<string, readonly string[]>, supportsSideQuestion = true): AvailableAgentProvider {
  const effort = (levels: readonly string[]) => ({ id: 'effort', label: 'Effort', mutable: true, options: levels.map(id => ({ id, name: id[0]!.toUpperCase() + id.slice(1) })) })
  const [first = ''] = Object.keys(models)
  return create(AvailableAgentProviderSchema, {
    provider,
    supportsSideQuestion,
    optionGroups: [
      { id: 'model', label: 'Model', mutable: true, defaultValue: first, currentValue: first, options: Object.entries(models).map(([id, levels]) => ({ id, name: `Model ${id}`, subGroups: [effort(levels)] })) },
      effort(models[first] ?? []),
    ],
  })
}

/** The provider lists of the app, with this list for each Worker. */
export function sideChatProviders(records: readonly AvailableAgentProvider[] | undefined): ReturnType<typeof createAvailableProvidersStore> {
  return {
    records: () => records && [...records],
    providers: () => records?.map(record => record.provider),
    loading: () => records === undefined,
    refreshingProvider: () => false,
    observe: () => () => {},
    refresh: async () => undefined,
    refreshProviderCatalog: async () => {},
    refreshWithCatalogs: async () => {},
  }
}

export function sideChatSnapshot(chatId: string, source: SideChatSource, ...turns: TestSideChatTurn[]) {
  return create(SideChatEventSchema, {
    event: {
      case: 'snapshot',
      value: create(SideChatSchema, {
        id: chatId,
        workspaceId: 'ws-saved',
        source,
        turns: turns.map(turn => create(SideChatTurnSchema, { state: SideChatTurnState.ANSWERED, agentId: 'agent', agentProvider: AgentProvider.CLAUDE_CODE, question: 'q', ...turn })),
      }),
    },
  })
}

export function sideChatDelta(turnId: string, text: string) {
  return create(SideChatEventSchema, { event: { case: 'textDelta', value: { turnId, text } } })
}

/** A real store over calls and watches that the test answers. */
export function sideChatsFixture() {
  return createRoot((dispose) => {
    const [workspaceId, setWorkspaceId] = createSignal('ws-1')
    const watches: { chatId: string, workerId: string, handlers: SideChatWatchHandlers, closed: boolean }[] = []
    const replies: ReturnType<typeof deferred<void>>[] = []
    let ids = 0
    const ask = vi.fn((_workerId: string, _request: { chatId: string, turnId: string, question: string, create?: unknown }) => {
      const reply = deferred<void>()
      replies.push(reply)
      return reply.promise
    })
    const stop = vi.fn(async () => {})
    const notify = vi.fn()
    const steps = vi.fn(async (_workerId: string, _request: { chatId: string, turnId: string, afterOrdinal: number }) => ({ messages: [] as AgentChatMessage[], hasMore: false }))
    const agents = vi.fn((): SideChatAgent[] => [sideChatAgent, { ...sideChatAgent, agentId: 'other', title: 'Other', workerId: 'worker-2' }])
    const resolve = vi.fn((): SideChatAgent | undefined => sideChatAgent)
    const store = createSideChatsStore({
      workspaceId,
      agents: { agents, resolve, accepts: agent => agent.supportsSideQuestion === true },
      generateId: () => `id-${++ids}`,
      ask,
      stop,
      steps,
      notify,
      watch: (workerId, chatId, handlers) => {
        const watch = { workerId, chatId, handlers, closed: false }
        watches.push(watch)
        const close = () => {
          watch.closed = true
        }
        return { close }
      },
    })
    const openWatches = () => watches.filter(watch => !watch.closed)
    return { store, ask, stop, steps, notify, agents, resolve, watches, openWatches, replies, setWorkspaceId, dispose }
  })
}

/** Two lines of a file in a checkout. */
export const codeSource = create(SideChatSourceSchema, {
  subject: {
    case: 'anchor',
    value: create(ReviewCommentAnchorSchema, {
      target: { case: 'fileLines', value: { filePath: 'src/backoff.go', workingDir: '/repo', diffBase: 'working', startLine: 18, endLine: 19 } },
    }),
  },
  workerId: 'worker',
  excerpt: 'ceiling := 1\nreturn ceiling',
})

export type SideChatsFixture = ReturnType<typeof sideChatsFixture>

/** The Worker accepts a question. */
export async function acceptQuestion(f: SideChatsFixture, index = f.replies.length - 1) {
  f.replies[index]!.resolve()
  await flush()
}

export async function failQuestion(f: SideChatsFixture, error: Error, index = f.replies.length - 1) {
  f.replies[index]!.reject(error)
  await flush()
}
