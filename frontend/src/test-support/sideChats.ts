import type { SideChatWatchHandlers } from '~/api/workerRpc'
import type { SideChatAgent } from '~/components/shell/sideChatTarget'
import type { SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { vi } from 'vitest'
import { AgentProvider, SideChatEventSchema, SideChatSchema, SideChatSourceKind, SideChatSourceSchema, SideChatTurnSchema, SideChatTurnState } from '~/generated/proto/leapmux/v1/agent_pb'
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
}
export const refusedError = new ChannelError('rpc', 'This side chat is still answering.', { code: Code.FailedPrecondition })
export const lostError = new ChannelError('transport', 'The connection dropped.')
export const deletedError = new ChannelError('stream', 'side chat not found', { code: Code.NotFound })

export interface TestSideChatTurn { id: string, question?: string, answer?: string, failure?: string, state?: SideChatTurnState }

export function sideChatSnapshot(chatId: string, source: SideChatSource, ...turns: TestSideChatTurn[]) {
  return create(SideChatEventSchema, {
    event: {
      case: 'snapshot',
      value: create(SideChatSchema, {
        id: chatId,
        workspaceId: 'ws-saved',
        source,
        turns: turns.map(turn => create(SideChatTurnSchema, { state: SideChatTurnState.ANSWERED, agentId: 'agent', question: 'q', ...turn })),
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
    const agents = vi.fn((): SideChatAgent[] => [sideChatAgent, { ...sideChatAgent, agentId: 'other', title: 'Other', workerId: 'worker-2' }])
    const resolve = vi.fn((): SideChatAgent | undefined => sideChatAgent)
    const store = createSideChatsStore({
      workspaceId,
      agents: { agents, resolve },
      generateId: () => `id-${++ids}`,
      ask,
      stop,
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
    return { store, ask, stop, notify, agents, resolve, watches, openWatches, replies, setWorkspaceId, dispose }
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
