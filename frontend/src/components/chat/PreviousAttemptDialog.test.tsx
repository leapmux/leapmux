import type { MessageContextResolver } from './messageContextResolver'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { For, onMount } from 'solid-js'
import { afterEach, expect, it, vi } from 'vitest'
import { workerAgent } from '~/api/workerRpc'
import { AgentProvider, ListAgentMessagesResponseSchema, MessagePageAnchor } from '~/generated/proto/leapmux/v1/agent_pb'
import { messageSpanIdentity } from '~/lib/messageSpan'
import { deferred } from '~/test-support/async'
import { makeMessage, makeTranscriptMessage } from '~/test-support/messageFactory'
import { PreviousAttemptDialog } from './PreviousAttemptDialog'
import './providers/commandcode/plugin'

const revealSearchMatchMock = vi.hoisted(() => vi.fn())
const chatProps = vi.hoisted(() => ({ current: undefined as { sourceWorkerId?: string, artifactWorkerId?: string, tabTitle?: (id: string) => string | undefined } | undefined }))

vi.mock('./ChatView', () => ({
  ChatView: (props: {
    messages: AgentChatMessage[]
    messageContext?: MessageContextResolver
    onScrollApiReady?: (api: { revealSearchMatch: (...args: unknown[]) => void }) => void
    sourceWorkerId?: string
    artifactWorkerId?: string
    tabTitle?: (id: string) => string | undefined
  }) => {
    chatProps.current = props
    onMount(() => {
      props.onScrollApiReady?.({ revealSearchMatch: revealSearchMatchMock })
    })
    return (
      <ol aria-label="Transcript">
        <For each={props.messages}>
          {message => (
            <li data-related-request={props.messageContext?.request(messageSpanIdentity(message))?.message.id}>{message.id}</li>
          )}
        </For>
      </ol>
    )
  },
}))

afterEach(() => {
  vi.restoreAllMocks()
  revealSearchMatchMock.mockReset()
})

it('keeps the exact attempt and the older cursor when retrying a failed page', async () => {
  const latest = create(ListAgentMessagesResponseSchema, {
    messages: [makeMessage({ id: 'Latest message', seq: 8n })],
    hasMore: true,
  })
  const earlier = create(ListAgentMessagesResponseSchema, {
    messages: [makeMessage({ id: 'Earlier message', seq: 3n })],
  })
  const list = vi.spyOn(workerAgent, 'listAgentMessages')
    .mockResolvedValueOnce(latest)
    .mockRejectedValueOnce(new Error('The channel closed.'))
    .mockResolvedValueOnce(earlier)

  render(() => <PreviousAttemptDialog agentId="source" workerId="worker" onClose={() => {}} />)
  await screen.findByText('Latest message')
  fireEvent.click(screen.getByRole('button', { name: 'Load Earlier Messages' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the previous transcript.')
  expect(screen.getByText('Latest message')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByText('Earlier message')
  expect(screen.getAllByRole('listitem').map(row => row.textContent)).toEqual(['Earlier message', 'Latest message'])
  expect(screen.queryByRole('button', { name: 'Load Earlier Messages' })).toBeNull()
  expect(list.mock.calls.map(([workerId, request]) => [workerId, request.agentId, request.historicalAttempt, request.anchor, request.cursorSeq])).toEqual([
    ['worker', 'source', true, MessagePageAnchor.LATEST, undefined],
    ['worker', 'source', true, MessagePageAnchor.BEFORE, 8n],
    ['worker', 'source', true, MessagePageAnchor.BEFORE, 8n],
  ])
})

it('pairs a historical tool result with its request after an earlier page loads', async () => {
  const toolRow = (id: string, seq: bigint, event: object) => makeTranscriptMessage({
    id,
    provider: AgentProvider.COMMAND_CODE,
    spanId: 'native-read',
    agentSessionId: 'historical-session',
    content: { type: 'event', event: { toolCallId: 'native-read', toolName: 'read_file', ...event } },
  }, seq)
  const result = toolRow('Finished read', 8n, { type: 'tool_completed', result: [{ type: 'text', text: 'File contents' }] })
  const request = toolRow('Requested read', 3n, { type: 'tool_queued', input: { file_path: '/repo/retry.ts' } })
  const list = vi.spyOn(workerAgent, 'listAgentMessages')
    .mockResolvedValueOnce(create(ListAgentMessagesResponseSchema, { messages: [result], hasMore: true }))
    .mockResolvedValueOnce(create(ListAgentMessagesResponseSchema, { messages: [request] }))

  render(() => <PreviousAttemptDialog agentId="source" workerId="worker" onClose={() => {}} />)
  const renderedResult = await screen.findByText('Finished read')
  expect(renderedResult).not.toHaveAttribute('data-related-request')
  fireEvent.click(screen.getByRole('button', { name: 'Load Earlier Messages' }))
  await screen.findByText('Requested read')
  expect(renderedResult).toHaveAttribute('data-related-request', request.id)
  expect(list.mock.calls[1]?.[1]).toMatchObject({ agentId: 'source', historicalAttempt: true, cursorSeq: 8n })
})

it('aborts a pending historical request when the view closes', () => {
  const reply = deferred<Awaited<ReturnType<typeof workerAgent.listAgentMessages>>>()
  const list = vi.spyOn(workerAgent, 'listAgentMessages').mockReturnValue(reply.promise)
  const removed = render(() => <PreviousAttemptDialog agentId="source" workerId="worker" onClose={() => {}} />).unmount
  expect(screen.getByRole('status')).toHaveTextContent('Loading the previous transcript…')
  const signal = list.mock.calls[0]?.[2]?.signal
  expect(signal?.aborted).toBe(false)
  removed()
  expect(signal?.aborted).toBe(true)
})

it('loads around targetSeq, preserves the cursor on initial retry, and reveals the matched message', async () => {
  const targeted = create(ListAgentMessagesResponseSchema, {
    messages: [makeMessage({ id: 'Target message', seq: 42n })],
    hasMore: true,
  })
  const list = vi.spyOn(workerAgent, 'listAgentMessages')
    .mockRejectedValueOnce(new Error('temporary disconnect'))
    .mockResolvedValueOnce(targeted)

  render(() => (
    <PreviousAttemptDialog
      agentId="source"
      workerId="worker"
      targetSeq={42n}
      targetMessageId="Target message"
      targetPartId="part-1"
      targetPartField="tool_output"
      highlightQuery="retryDelay"
      onClose={() => {}}
    />
  ))

  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the previous transcript.')
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByText('Target message')

  expect(list.mock.calls.map(([workerId, request]) => [workerId, request.agentId, request.historicalAttempt, request.anchor, request.cursorSeq])).toEqual([
    ['worker', 'source', true, MessagePageAnchor.BEFORE, 43n],
    ['worker', 'source', true, MessagePageAnchor.BEFORE, 43n],
  ])
  expect(revealSearchMatchMock).toHaveBeenCalledWith(42n, 'Target message', 'part-1', 'retryDelay', 'tool_output')
})

it('lets the user ask about the attempt, but not comment on it', async () => {
  vi.spyOn(workerAgent, 'listAgentMessages').mockResolvedValue(create(ListAgentMessagesResponseSchema, { messages: [makeMessage({ id: 'Only message', seq: 1n })] }))
  render(() => <PreviousAttemptDialog agentId="source" agentTitle="Planner" workerId="worker" onClose={() => {}} />)
  await screen.findByText('Only message')
  expect(chatProps.current?.sourceWorkerId).toBe('worker')
  expect(chatProps.current?.tabTitle?.('source')).toBe('Planner')
  expect(chatProps.current?.tabTitle?.('another')).toBeUndefined()
  // A comment needs this Worker ID, and the drawer could not jump to an attempt that no tab shows.
  expect(chatProps.current?.artifactWorkerId).toBeUndefined()
})
