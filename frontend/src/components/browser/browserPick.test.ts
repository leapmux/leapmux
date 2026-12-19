import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ProviderPlugin } from '~/components/chat/providers/registry'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { __resetProviderRegistryForTest, registerProvider } from '~/components/chat/providers/registry'
import { AgentInputKind, AgentInputQueueSnapshotSchema, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserPickSchema } from '~/generated/proto/leapmux/v1/browser_pb'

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

const { formatPickMessage, pickAttachments, sendPick } = await import('./browserPick')

const BLOCK = [
  '```leapmux-browser-pick',
  'tab: b1 page: p1 url: http://localhost:5173/settings',
  'element: button "Save changes" ref=e42',
  '```',
  'Act on it with `leapmux browser … e42 --tab b1`; for an image, run `leapmux browser screenshot e42 --tab b1`; see `leapmux guide browser`.',
].join('\n')

function pick(init: MessageInitShape<typeof BrowserPickSchema> = {}) {
  return create(BrowserPickSchema, {
    pickId: 'k1',
    pageId: 'p1',
    url: 'http://localhost:5173/settings',
    ref: 'e42',
    role: 'button',
    name: 'Save changes',
    cropPng: new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    block: BLOCK,
    ...init,
  })
}

/** A plugin that states only its attachment capability. */
function pluginWithImages(image: boolean): ProviderPlugin {
  return {
    transcript: {
      classify: () => ({} as never),
      spanRole: () => 'other',
      extractRow: () => null,
      extractDivider: () => null,
    },
    configuration: {
      attachments: {
        text: true,
        image,
        pdf: false,
        audio: false,
        binary: false,
      },
    },
  }
}

function snapshot(init: MessageInitShape<typeof AgentInputQueueSnapshotSchema>) {
  return create(AgentInputQueueSnapshotSchema, init)
}

beforeEach(() => {
  __resetProviderRegistryForTest()
  registerProvider(AgentProvider.CLAUDE_CODE, pluginWithImages(true))
  registerProvider(AgentProvider.DEVIN, pluginWithImages(false))
})

afterEach(() => {
  vi.clearAllMocks()
})

describe('formatPickMessage', () => {
  it('puts the note, a blank line, then the block unchanged', () => {
    expect(formatPickMessage(pick(), 'Why is this button grey?'))
      .toBe(`Why is this button grey?\n\n${BLOCK}`)
  })

  it('keeps the block whole after a note that holds a code fence', () => {
    const note = 'Make it look like this:\n```css\n.save { color: red }\n```'
    const message = formatPickMessage(pick(), note)
    expect(message.startsWith(`${note}\n\n`)).toBe(true)
    // The block follows the note, so its own fence opens after the note's
    // fence closed, and it ends the message intact.
    expect(message.slice(note.length + 2)).toBe(BLOCK)
  })

  it('sends the block alone for a note of white space', () => {
    expect(formatPickMessage(pick(), '')).toBe(BLOCK)
    expect(formatPickMessage(pick(), '  \n\t ')).toBe(BLOCK)
  })

  it('trims the white space around a note', () => {
    expect(formatPickMessage(pick(), '\n  Fix the padding.  \n')).toBe(`Fix the padding.\n\n${BLOCK}`)
  })
})

describe('pickAttachments', () => {
  it('attaches the crop as a PNG named after the ref for a provider with image attachments', () => {
    const crop = new Uint8Array([1, 2, 3])
    expect(pickAttachments(pick({ cropPng: crop }), AgentProvider.CLAUDE_CODE)).toEqual([
      { filename: 'pick-e42.png', mimeType: 'image/png', data: crop },
    ])
  })

  it('attaches nothing for a provider without image attachments', () => {
    expect(pickAttachments(pick(), AgentProvider.DEVIN)).toEqual([])
  })

  it('attaches nothing for a provider that no plugin registered, or for no provider', () => {
    expect(pickAttachments(pick(), AgentProvider.CODEX)).toEqual([])
    expect(pickAttachments(pick(), undefined)).toEqual([])
  })

  it('attaches nothing for a pick without a crop', () => {
    expect(pickAttachments(pick({
      cropPng: new Uint8Array(),
    }), AgentProvider.CLAUDE_CODE)).toEqual([])
  })

  it('keeps a file name of word characters whatever the ref holds', () => {
    expect(pickAttachments(pick({ ref: '../e 1' }), AgentProvider.CLAUDE_CODE)[0]?.filename).toBe('pick-___e_1.png')
    expect(pickAttachments(pick({ ref: '' }), AgentProvider.CLAUDE_CODE)[0]?.filename).toBe('pick-element.png')
  })
})

describe('sendPick', () => {
  const attachment = {
    filename: 'pick-e42.png',
    mimeType: 'image/png',
    data: new Uint8Array([1]),
  }

  it('enqueues a user message for the explicit agent, and steers nothing in queue mode', async () => {
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({
        activeTurn: true,
        items: [
          { id: 'in-1', canSteer: true },
        ],
      }),
    })
    const result = await sendPick({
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
    expect(result).toEqual({ inputId: 'in-1', steered: false })
  })

  it('mints a new input id when the caller gives none', async () => {
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({}),
    })
    const first = await sendPick({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'queue',
    })
    const second = await sendPick({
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
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({
        activeTurn: true,
        items: [
          { id: 'other', canSteer: false },
          { id: 'in-1', canSteer: true },
        ],
      }),
    })
    rpc.steerQueuedAgentInput.mockResolvedValue({
      snapshot: snapshot({}),
    })
    const result = await sendPick({
      agentId: 'agent-2',
      workerId: 'w-1',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(rpc.steerQueuedAgentInput).toHaveBeenCalledExactlyOnceWith('w-1', { agentId: 'agent-2', inputId: 'in-1' })
    expect(result).toEqual({ inputId: 'in-1', steered: true })
  })

  it('leaves the pick queued when the queued item reports can_steer false', async () => {
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({
        activeTurn: true,
        items: [
          { id: 'in-1', canSteer: false },
        ],
      }),
    })
    const result = await sendPick({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    expect(result).toEqual({ inputId: 'in-1', steered: false })
  })

  it('steers nothing when the queue already delivered the pick, or answered no snapshot', async () => {
    rpc.enqueueAgentInput.mockResolvedValueOnce({
      snapshot: snapshot({
        items: [
          { id: 'someone-else', canSteer: true },
        ],
      }),
    })
    rpc.enqueueAgentInput.mockResolvedValueOnce({ snapshot: undefined })
    const delivered = await sendPick({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    const unanswered = await sendPick({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-2',
    })
    expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    expect(delivered).toEqual({ inputId: 'in-1', steered: false })
    expect(unanswered).toEqual({ inputId: 'in-2', steered: false })
  })

  // The Worker's snapshot holds the id that this call minted, so the steer must
  // find the item by that id, not by one that the caller gave.
  it('steers the queued item under the id that it minted', async () => {
    rpc.enqueueAgentInput.mockImplementation(async (_workerId: string, request: { inputId: string }) => ({
      snapshot: snapshot({
        activeTurn: true,
        items: [
          { id: request.inputId, canSteer: true },
        ],
      }),
    }))
    rpc.steerQueuedAgentInput.mockResolvedValue({
      snapshot: snapshot({}),
    })
    const result = await sendPick({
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
    expect(result).toEqual({ inputId: minted, steered: true })
  })

  // The request holds a read-only list; the RPC receives its own copy.
  it('sends a copy of the attachments, in their order', async () => {
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({}),
    })
    const second = {
      filename: 'b.png',
      mimeType: 'image/png',
      data: new Uint8Array([2]),
    }
    const attachments = Object.freeze([attachment, second])
    await sendPick({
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

  it('resolves with the steer error, because the enqueue already holds the pick', async () => {
    const refusal = new Error('a ZCode steer carries text only, so "pick-e42.png" goes in the next turn')
    rpc.enqueueAgentInput.mockResolvedValue({
      snapshot: snapshot({
        items: [
          { id: 'in-1', canSteer: true },
        ],
      }),
    })
    rpc.steerQueuedAgentInput.mockRejectedValue(refusal)
    const result = await sendPick({
      agentId: 'a',
      workerId: 'w',
      message: 'm',
      attachments: [],
      mode: 'steer',
      inputId: 'in-1',
    })
    expect(result).toEqual({ inputId: 'in-1', steered: false, steerError: refusal })
  })

  it('rejects when the enqueue fails, and steers nothing', async () => {
    const failure = new Error('the channel closed')
    rpc.enqueueAgentInput.mockRejectedValue(failure)
    await expect(sendPick({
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
