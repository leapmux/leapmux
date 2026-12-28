import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ChatWindowChange } from '~/stores/chat.store'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { decodeImageBytes, MAX_INLINE_IMAGE_BASE64_LEN } from '~/lib/imageBlocks'
import { deferred, settle } from '~/test-support/async'
import { testMessageContext } from '~/test-support/messageContext'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { ChatImageViewer } from './ChatImageViewer'
import './providers/claude/plugin'
import '~/components/chat/providers'

// A one-pixel PNG's first bytes; only the decode matters here, not the image.
const PNG_BASE64 = 'iVBORw0KGgo='
// The first bytes of a JPEG, for a second image that differs from the first.
const JPEG_BASE64 = '/9j/4AAQSkZJRg=='
const PNG_BYTES = [
  0x89,
  0x50,
  0x4E,
  0x47,
  0x0D,
  0x0A,
  0x1A,
  0x0A,
]

describe('decodeImageBytes', () => {
  it('decodes inline base64 with its stated mime type', () => {
    const decoded = decodeImageBytes({ data: PNG_BASE64, mimeType: 'image/png' })
    expect(decoded?.mimeType).toBe('image/png')
    expect([
      ...(decoded?.content ?? []),
    ]).toEqual(PNG_BYTES)
  })

  it('decodes a pre-formed data URL, taking the mime from the URL', () => {
    const decoded = decodeImageBytes({ url: `data:image/jpeg;base64,${PNG_BASE64}` })
    expect(decoded?.mimeType).toBe('image/jpeg')
    expect([
      ...(decoded?.content ?? []),
    ]).toEqual(PNG_BYTES)
  })

  it('refuses base64 with no mime type, which no blob could be built from', () => {
    expect(decodeImageBytes({ data: PNG_BASE64 })).toBeNull()
  })

  it('refuses an external URL: nothing local to open, and fetching would leak', () => {
    expect(decodeImageBytes({ url: 'https://example.com/x.png' })).toBeNull()
  })

  it('refuses a non-base64 data URL', () => {
    expect(decodeImageBytes({ url: 'data:image/png,rawbytes' })).toBeNull()
  })

  // The tab addresses its image by (agent, seq, index) and re-resolves it at
  // open time, so the source it decodes is not necessarily the one the click
  // validated -- a same-seq message merge can move index N. Applying the SAME
  // policy the transcript row applies is what keeps the two from disagreeing.
  it('decodes an SVG, which the transcript row draws and the file viewer already did', () => {
    const decoded = decodeImageBytes({ data: PNG_BASE64, mimeType: 'image/svg+xml' })
    expect(decoded?.mimeType).toBe('image/svg+xml')
  })

  it('refuses a type the row refuses, so the two cannot disagree', () => {
    expect(decodeImageBytes({ data: PNG_BASE64, mimeType: 'application/pdf' })).toBeNull()
  })

  it('refuses a payload past the inline size cap', () => {
    const huge = 'A'.repeat(MAX_INLINE_IMAGE_BASE64_LEN + 1)
    expect(decodeImageBytes({ data: huge, mimeType: 'image/png' })).toBeNull()
  })

  // A parameter must not reach the Blob type, or the tab and the row describe
  // the same bytes two ways.
  it('drops a data-URL parameter from the mime it hands the blob', () => {
    const decoded = decodeImageBytes({ url: `data:image/png;charset=utf-8;base64,${PNG_BASE64}` })
    expect(decoded?.mimeType).toBe('image/png')
  })

  it('refuses a data URL with no comma', () => {
    expect(decodeImageBytes({ url: 'data:image/png;base64' })).toBeNull()
  })

  it('returns null rather than throwing on undecodable base64', () => {
    expect(decodeImageBytes({ data: '!!!not base64!!!', mimeType: 'image/png' })).toBeNull()
  })

  it('returns null for a source with nothing in it', () => {
    expect(decodeImageBytes({})).toBeNull()
  })
})

/**
 * One tool_result carrying `blocks` as its content, as Claude spells it.
 *
 * Built through the real message factory and read back through the real Claude
 * plugin, so the viewer resolves its index exactly as the chat row produced it.
 * A hand-built `ImageResultSource` would prove only that the Switch below works
 * on a shape nothing sends.
 */
function claudeImageMessage(blocks: unknown[], seq = 7n): AgentChatMessage {
  return makeMessage({
    seq,
    spanType: 'mcp__playwright__screenshot',
    agentProvider: AgentProvider.CLAUDE_CODE,
    content: rawContent({
      type: 'user',
      message: {
        role: 'user',
        content: [
          { type: 'tool_result', tool_use_id: 'r1', content: blocks },
        ],
      },
    }),
  })
}

function renderViewer(message: AgentChatMessage | undefined) {
  const fetchMessage = vi.fn(async () => undefined)
  const result = render(() => (
    <ChatImageViewer
      workerId="w-1"
      agentId="a-1"
      seq={7n}
      imageIndex={0}
      title="screenshot"
      messages={testMessageContext({
        messageBySeq: () => message,
        fetchMessage,
      })}
    />
  ))
  return { ...result, fetchMessage }
}

describe('ChatImageViewer', () => {
  it('resolves a nested diagram by its position in the assistant message', async () => {
    const message = makeMessage({
      seq: 7n,
      agentProvider: AgentProvider.CLAUDE_CODE,
      content: rawContent({
        type: 'assistant',
        message: { role: 'assistant', content: [
          { type: 'text', text: '```mermaid\ngraph LR\n  A --> B\n```\n\n> ```mermaid\n> graph LR\n>   Build --> Deploy\n> ```' },
        ] },
      }),
    })
    const view = render(() => (
      <ChatImageViewer
        workerId="w-1"
        agentId="a-1"
        seq={7n}
        imageIndex={1}
        messages={testMessageContext({ fetchMessage: async () => message })}
      />
    ))
    await waitFor(() => expect(view.container.querySelector('[data-panzoom-surface] svg')).toHaveTextContent('Deploy'))
    expect(view.getByRole('button', { name: 'Copy Source' })).toBeVisible()
    expect(view.getByRole('button', { name: 'Download SVG' })).toBeVisible()
    expect(view.queryByRole('button', { name: 'Open in Tab' })).toBeNull()
  })

  it('reports a missing diagram when its index no longer exists', async () => {
    const view = renderViewer(makeMessage({
      seq: 7n,
      agentProvider: AgentProvider.CLAUDE_CODE,
      content: rawContent({
        type: 'assistant',
        message: { role: 'assistant', content: [{ type: 'text', text: 'Only text.' }] },
      }),
    }))
    expect(await view.findByText('This diagram is unavailable.')).toBeVisible()
    expect(view.queryByRole('toolbar')).toBeNull()
  })

  it('draws the image the reference points at, resolved from the loaded window', async () => {
    const { container, fetchMessage } = renderViewer(
      claudeImageMessage([
        { type: 'image', data: PNG_BASE64, mimeType: 'image/png' },
      ]),
    )

    const img = await waitFor(() => {
      const el = container.querySelector('img')
      expect(el).not.toBeNull()
      return el!
    })
    // A blob URL, never the base64: the pixels reach the DOM as an object URL
    // this component owns and revokes, not as a megabyte-long attribute.
    expect(img.getAttribute('src')).toMatch(/^blob:/)
    expect(img.getAttribute('alt')).toBe('screenshot')
    // Rendered inside the shared PanZoomImage / PanZoomToolbar viewport.
    expect(container.querySelector('[role="toolbar"][aria-label="Zoom controls"]')).not.toBeNull()
    expect(container.querySelector('[data-panzoom-surface] img')).toBe(img)
    // The message was already in the window, so nothing was fetched.
    expect(fetchMessage).not.toHaveBeenCalled()
  })

  it('draws a surviving image when full watch promotion replaces its pending lookup', async () => {
    const previous = deferred<AgentChatMessage | undefined>()
    const current = deferred<AgentChatMessage | undefined>()
    const fetchMessage = vi.fn<(_seq: bigint, _signal: AbortSignal) => Promise<AgentChatMessage | undefined>>()
      .mockReturnValueOnce(previous.promise)
      .mockReturnValueOnce(current.promise)
    let changeWindow!: (change: ChatWindowChange) => void
    const messages = testMessageContext({
      fetchMessage,
      subscribeWindowChanges: (observer) => {
        changeWindow = observer
        return () => undefined
      },
    })
    const { container } = render(() => (
      <ChatImageViewer workerId="w-1" agentId="a-1" seq={7n} imageIndex={0} title="screenshot" messages={messages} />
    ))
    expect(fetchMessage).toHaveBeenCalledTimes(1)

    changeWindow({ kind: 'promotion', signal: new AbortController().signal })
    expect(fetchMessage.mock.calls[0]?.[1].aborted).toBe(true)
    expect(fetchMessage).toHaveBeenCalledTimes(2)
    current.resolve(claudeImageMessage([
      { type: 'image', data: PNG_BASE64, mimeType: 'image/png' },
    ]))
    await settle()

    expect(container.querySelector('img')).toHaveAttribute('alt', 'screenshot')
    previous.reject(new DOMException('The request was superseded.', 'AbortError'))
    await settle()
    expect(container.querySelector('img')).toHaveAttribute('alt', 'screenshot')
  })

  it('says so when the message no longer holds an image at that index', async () => {
    const { container } = renderViewer(claudeImageMessage([
      { type: 'text', text: 'no image' },
    ]))
    await waitFor(() => {
      expect(container.textContent).toContain('no longer in the conversation')
    })
    expect(container.querySelector('img')).toBeNull()
  })

  // The guard branch. An image block can be legitimate and carry nothing -- an
  // Anthropic `source:{type:'file'}`, or an MCP server that states a type and
  // no payload -- and it keeps its index so the row and this tab still agree.
  // Without the branch this resolves `ready`, decodes to nothing, and the tab sits
  // on "Loading image…" forever.
  it('says so when the reference resolves to bytes it cannot decode', async () => {
    const { container } = renderViewer(claudeImageMessage([
      { type: 'image', mimeType: 'image/png' },
    ]))
    await waitFor(() => {
      expect(container.textContent).toContain('cannot be displayed')
    })
    expect(container.textContent).not.toContain('Loading image')
    expect(container.querySelector('img')).toBeNull()
  })

  // The tile passes each prop through a getter over the whole image tab, so a
  // patch of the tab notifies every prop, even one whose value it kept. Without
  // value memos that notification resolves the image again: the image unmounts,
  // its blob URL is revoked, the pan and zoom are lost, and it decodes again.
  it('keeps the image that it draws, and decodes it once, when a patch of the tab keeps the reference', async () => {
    const message = claudeImageMessage([
      { type: 'image', data: PNG_BASE64, mimeType: 'image/png' },
    ])
    const [windowMessages, append] = createSignal([message])
    const fetchMessage = vi.fn(async () => undefined)
    const messages = testMessageContext({
      messageBySeq: () => windowMessages()[0],
      fetchMessage,
    })
    const reference = {
      workerId: 'w-1',
      agentId: 'a-1',
      seq: 7n,
      imageIndex: 0,
    }
    const [tab, setTab] = createSignal(reference)
    const { container } = render(() => (
      <ChatImageViewer
        workerId={tab().workerId}
        agentId={tab().agentId}
        seq={tab().seq}
        imageIndex={tab().imageIndex}
        title="screenshot"
        messages={messages}
      />
    ))
    const drawn = await waitFor(() => {
      const el = container.querySelector('img')
      expect(el).not.toBeNull()
      return el!
    })
    const createObjectURL = vi.spyOn(URL, 'createObjectURL')

    const surface = container.querySelector<HTMLElement>('[data-panzoom-surface]')!
    Object.defineProperties(drawn, {
      naturalWidth: { value: 64 },
      naturalHeight: { value: 64 },
    })
    fireEvent.load(drawn)
    fireEvent.click(container.querySelector('[aria-label="Actual Size (100%)"]')!)
    fireEvent.click(container.querySelector('[aria-label="Zoom In"]')!)
    await flushAnimationFrames()
    const transform = parseTransform(surface)
    expect(transform.scale).toBeCloseTo(1.25)
    const url = drawn.src
    expect(url).toMatch(/^blob:/u)
    append([
      message,
      claudeImageMessage([]),
    ])
    setTab({ ...reference })
    await settle()
    await flushAnimationFrames()

    expect(container.querySelector('[data-panzoom-surface]')).toBe(surface)
    expect(parseTransform(surface)).toEqual(transform)
    expect(fetchMessage).not.toHaveBeenCalled()
    expect(container.querySelector('img')).toBe(drawn)
    expect(drawn.src).toBe(url)
    expect(createObjectURL).not.toHaveBeenCalled()
    createObjectURL.mockRestore()
  })

  // The memos pass a real change on: a patch that points the tab at another
  // image draws that image.
  it('draws the image that a patch of the tab points at instead', async () => {
    const message = claudeImageMessage([
      { type: 'image', data: PNG_BASE64, mimeType: 'image/png' },
      { type: 'image', data: JPEG_BASE64, mimeType: 'image/jpeg' },
    ])
    const messages = testMessageContext({
      messageBySeq: () => message,
      fetchMessage: vi.fn(async () => undefined),
    })
    const reference = {
      workerId: 'w-1',
      agentId: 'a-1',
      seq: 7n,
      imageIndex: 0,
    }
    const [tab, setTab] = createSignal(reference)
    const { container } = render(() => (
      <ChatImageViewer
        workerId={tab().workerId}
        agentId={tab().agentId}
        seq={tab().seq}
        imageIndex={tab().imageIndex}
        title="screenshot"
        messages={messages}
      />
    ))
    const first = await waitFor(() => {
      const el = container.querySelector('img')
      expect(el).not.toBeNull()
      return el!
    })
    const createObjectURL = vi.spyOn(URL, 'createObjectURL')

    setTab({ ...reference, imageIndex: 1 })

    const second = await waitFor(() => {
      const el = container.querySelector('img')
      expect(el).not.toBeNull()
      expect(el).not.toBe(first)
      return el!
    })
    expect(second.getAttribute('src')).toMatch(/^blob:/)
    expect(createObjectURL).toHaveBeenCalledOnce()
    expect((createObjectURL.mock.calls[0]![0] as Blob).type).toBe('image/jpeg')
    createObjectURL.mockRestore()
  })
})
