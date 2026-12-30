import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentInputKind, EnqueueAgentInputResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'

const rpc = vi.hoisted(() => ({
  enqueueAgentInput: vi.fn(),
  steerQueuedAgentInput: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerAgentInput: {
    enqueueAgentInput: rpc.enqueueAgentInput,
    steerQueuedAgentInput: rpc.steerQueuedAgentInput,
  },
}))

const { sendAgentInput } = await import('./sendAgentInput')

function answer(init: MessageInitShape<typeof EnqueueAgentInputResponseSchema>) {
  return create(EnqueueAgentInputResponseSchema, init)
}

afterEach(() => {
  vi.clearAllMocks()
})

describe('sendAgentInput', () => {
  const attachment = {
    filename: 'pick-e42.png',
    mimeType: 'image/png',
    data: new Uint8Array([1]),
  }

  it('enqueues a user message for the explicit agent, and steers nothing in queue mode', async () => {
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {
        activeTurn: true,
        items: [
          { id: 'in-1', canSteer: true },
        ],
      },
    }))
    const result = await sendAgentInput({
      agentId: 'agent-2',
      workerId: 'w-1',
      message: 'hello',
      attachments: [attachment],
      mode: 'queue',
      inputId: 'in-1',
    })
    expect(rpc.enqueueAgentInput).toHaveBeenCalledExactlyOnceWith('w-1', {
      agentId: 'agent-2',
      inputId: 'in-1',
      kind: AgentInputKind.USER_MESSAGE,
      text: 'hello',
      attachments: [attachment],
    })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    expect(result).toEqual({ inputId: 'in-1', steered: false, held: true })
  })

  it('mints a new input id when the caller gives none', async () => {
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {},
    }))
    const first = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'queue',
    })
    const second = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'queue',
    })
    expect(first.inputId).not.toBe('')
    expect(second.inputId).not.toBe(first.inputId)
    expect(rpc.enqueueAgentInput.mock.calls[0]?.[1]).toMatchObject({ inputId: first.inputId })
  })

  it('steers the queued item when it reports can_steer', async () => {
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {
        activeTurn: true,
        items: [
          { id: 'other', canSteer: false },
          { id: 'in-1', canSteer: true },
        ],
      },
    }))
    rpc.steerQueuedAgentInput.mockResolvedValue({})
    const result = await sendAgentInput({
      agentId: 'agent-2',
      workerId: 'w-1',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(rpc.steerQueuedAgentInput).toHaveBeenCalledExactlyOnceWith('w-1', { agentId: 'agent-2', inputId: 'in-1' })
    expect(result).toEqual({ inputId: 'in-1', steered: true, held: true })
  })

  it('leaves the message queued when the queued item reports can_steer false', async () => {
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {
        activeTurn: true,
        items: [
          { id: 'in-1', canSteer: false },
        ],
      },
    }))
    const result = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    expect(result).toEqual({ inputId: 'in-1', steered: false, held: true })
  })

  it('steers nothing when the queue already delivered the message, or answered no snapshot', async () => {
    rpc.enqueueAgentInput.mockResolvedValueOnce(answer({
      snapshot: {
        items: [
          { id: 'someone-else', canSteer: true },
        ],
      },
    }))
    rpc.enqueueAgentInput.mockResolvedValueOnce(answer({}))
    const delivered = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    const unanswered = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-2',
    })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    expect(delivered).toEqual({ inputId: 'in-1', steered: false, held: false })
    expect(unanswered).toEqual({ inputId: 'in-2', steered: false, held: false })
  })

  // The Worker's snapshot holds the id that this call minted, so the steer must
  // find the item by that id, not by one that the caller gave.
  it('steers the queued item under the id that it minted', async () => {
    rpc.enqueueAgentInput.mockImplementation(async (_workerId: string, request: { inputId: string }) => answer({
      snapshot: {
        activeTurn: true,
        items: [
          { id: request.inputId, canSteer: true },
        ],
      },
    }))
    rpc.steerQueuedAgentInput.mockResolvedValue({})
    const result = await sendAgentInput({
      agentId: 'agent-2',
      workerId: 'w-1',
      message: 'm',
      attachments: [],
      mode: 'steer',
    })
    const minted = rpc.enqueueAgentInput.mock.calls[0]?.[1].inputId
    expect(minted).toEqual(expect.any(String))
    expect(minted).not.toBe('')
    expect(rpc.steerQueuedAgentInput).toHaveBeenCalledExactlyOnceWith('w-1', { agentId: 'agent-2', inputId: minted })
    expect(result).toEqual({ inputId: minted, steered: true, held: true })
  })

  // The request holds a read-only list; the RPC receives its own copy.
  it('sends a copy of the attachments, in their order', async () => {
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {},
    }))
    const second = {
      filename: 'b.png',
      mimeType: 'image/png',
      data: new Uint8Array([2]),
    }
    const attachments = Object.freeze([attachment, second])
    await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments,
      mode: 'queue',
      inputId: 'in-1',
    })
    const sent = rpc.enqueueAgentInput.mock.calls[0]?.[1].attachments
    expect(sent).toEqual([attachment, second])
    expect(sent).not.toBe(attachments)
  })

  it('resolves with the steer error, because the enqueue already holds the message', async () => {
    const refusal = new Error('a ZCode steer carries text only, so "pick-e42.png" goes in the next turn')
    rpc.enqueueAgentInput.mockResolvedValue(answer({
      snapshot: {
        items: [
          { id: 'in-1', canSteer: true },
        ],
      },
    }))
    rpc.steerQueuedAgentInput.mockRejectedValue(refusal)
    const result = await sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(result).toEqual({ inputId: 'in-1', steered: false, held: true, steerError: refusal })
  })

  it('holds a replayed message that the agent already read, and not one that left the queue', async () => {
    const replay = { agentId: 'a', workerId: 'w', message: 'm', mode: 'steer', inputId: 'in-1' } as const
    rpc.enqueueAgentInput.mockResolvedValueOnce(answer({ snapshot: {}, acceptedSeq: 7n }))
    rpc.enqueueAgentInput.mockResolvedValueOnce(answer({ snapshot: {} }))
    expect(await sendAgentInput(replay)).toEqual({ inputId: 'in-1', steered: false, held: true })
    expect(await sendAgentInput(replay)).toEqual({ inputId: 'in-1', steered: false, held: false })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
  })

  it('rejects when the enqueue fails, and steers nothing', async () => {
    const failure = new Error('the channel closed')
    rpc.enqueueAgentInput.mockRejectedValue(failure)
    await expect(sendAgentInput({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
    })).rejects.toBe(failure)
    expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce()
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
  })
})
