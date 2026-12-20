import type { MessageCategory } from '../messageClassifier'
import type { MessageContentRenderContext } from '~/test-support/messageContentRenderer'
import { render, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { testImageActions } from '~/test-support/imageActions'
import { testMessageSources } from '~/test-support/messageRenderSources'
import { pngBase64 } from '~/test-support/pngFixture'
import { providerRowImages, providerToolMeta } from '~/test-support/toolCallFixture'
import { toolUseHeader } from '../toolStyles.css'
import { resolveMessageForRendering } from './registry'
import './claude/plugin'
import './codex/plugin'
import './opencode/plugin'
import './pi/plugin'
import '~/components/chat/providers'

const { renderMessageContent } = await import('~/test-support/messageContentRenderer')

const PNG = 'iVBORw0KGgo='
const PNG_DATA_URL = `data:image/png;base64,${PNG}`

function parsed(parentObject: Record<string, unknown>, provider: AgentProvider = AgentProvider.CLAUDE_CODE) {
  return resolveMessageForRendering({
    rawText: JSON.stringify(parentObject),
    topLevel: parentObject,
    parentObject,
    wrapper: null,
  }, provider)
}

function renderToolResult(provider: AgentProvider, payload: unknown, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_result' }
  return render(() => renderMessageContent(payload, context, category, provider))
}

function renderToolUse(provider: AgentProvider, toolUse: Record<string, unknown>, toolName: string, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_use' }
  return render(() => renderMessageContent(toolUse, context, category, provider))
}

// ---------------------------------------------------------------------------
// Claude
// ---------------------------------------------------------------------------

function claudeToolResult(content: unknown, toolUseResult?: Record<string, unknown>, isError = false) {
  return {
    type: 'user',
    message: {
      role: 'user',
      content: [
        {
          type: 'tool_result',
          tool_use_id: 'r1',
          content,
          ...(isError
            ? { is_error: true }
            : {}),
        },
      ],
    },
    ...(toolUseResult
      ? { tool_use_result: toolUseResult }
      : {}),
  }
}

describe('claude Read on an image', () => {
  // The reported bug: the row printed `![image](data:image/png;base64,…)` as
  // literal text inside the Read body's <pre>.
  it('renders an img instead of a base64 markdown string', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/png', data: PNG },
        },
      ],
      {
        type: 'image',
        file: { base64: PNG, type: 'image/png', originalSize: 136311 },
      },
    ), { spanType: 'Read' })
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
    expect(container.textContent ?? '').not.toContain('base64,')
  })

  it('reserves the box from the DISPLAY dimensions, which describe the bytes sent', () => {
    // Claude downsamples before sending, so `originalWidth/Height` describe a
    // picture nobody receives. Reserving from those would mis-size exactly the
    // large screenshots the reservation exists for.
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/png', data: PNG },
        },
      ],
      {
        type: 'image',
        file: {
          base64: PNG,
          type: 'image/png',
          dimensions: {
            originalWidth: 2480,
            originalHeight: 2400,
            displayWidth: 620,
            displayHeight: 600,
          },
        },
      },
    ), { spanType: 'Read' })
    expect(container.querySelector('img')?.getAttribute('style') ?? '').toContain('620 / 600')
  })

  it('renders a Bash result whose stdout was a data URI as an image', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/png', data: PNG },
        },
      ],
    ), { spanType: 'Bash' })
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
  })

  // A per-tool entry renders TEXT and never pixels, and `splitToolResultContent`
  // takes the images out of that text. Before the split they travelled inside it
  // as `![image](data:...)` and each entry's Markdown body drew them; afterwards
  // only the catch-all read `images`, so every tool with its own renderer --
  // Task/Agent, TaskOutput, WebFetch and nine more -- dropped the picture with no
  // placeholder and no log. Pi's renderer mounts the list beside its dispatch for
  // exactly this reason; Claude now does too.
  it('renders an image a subagent returned, whose tool has its own renderer', () => {
    // `Agent` has an entry in TOOL_RESULT_ENTRIES and `AgentResultBody` renders
    // text only, so this is the path the catch-all never reaches.
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/png', data: PNG },
        },
      ],
      { status: 'completed', description: 'screenshot the page', content: 'done' },
    ), { spanType: 'Agent' })
    expect(container.textContent ?? '').toContain('screenshot the page')
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
  })

  it('renders text and image together when a tool returns both', async () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult([
      { type: 'text', text: 'captured the page' },
      {
        type: 'image',
        source: { type: 'base64', media_type: 'image/png', data: PNG },
      },
    ]), { spanType: 'mcp__playwright__screenshot' })
    await settleWorkerReplies()
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
    expect(container.textContent ?? '').toContain('captured the page')
  })
})

// ---------------------------------------------------------------------------
// Codex
// ---------------------------------------------------------------------------

describe('codex image items', () => {
  it('renders the generated image and the prompt it was rendered from', () => {
    const item = {
      type: 'imageGeneration',
      id: 'gen-1',
      status: 'completed',
      revisedPrompt: 'a red bicycle, studio lighting',
      result: PNG,
    }
    const { container } = renderToolUse(AgentProvider.CODEX, { item, threadId: 't1' }, 'imageGeneration')
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
    expect(container.textContent ?? '').toContain('a red bicycle, studio lighting')
  })

  it('shows the header alone while generation is in progress (result is empty)', () => {
    const item = {
      type: 'imageGeneration',
      id: 'gen-1',
      status: 'in_progress',
      result: '',
    }
    const { container } = renderToolUse(AgentProvider.CODEX, { item, threadId: 't1' }, 'imageGeneration')
    expect(container.querySelector('img')).toBeNull()
    expect(container.textContent ?? '').toContain('Generate image')
  })

  it('surfaces the failure kind when generation failed', () => {
    const item = {
      type: 'imageGeneration',
      id: 'gen-1',
      status: 'failed',
      result: '',
      failure: { type: 'usageLimitExceeded', limitId: 'images', resetsAt: null },
    }
    const { container } = renderToolUse(AgentProvider.CODEX, { item, threadId: 't1' }, 'imageGeneration')
    expect(container.textContent ?? '').toContain('usageLimitExceeded')
  })

  it('loads a file-backed image and keeps one header for the view request and result', async () => {
    // Codex sends the view twice, as `item/started` and `item/completed`, and each
    // frame states its own status. The picture rides the finished one: a row that
    // says the call still runs carries none (invariant I1).
    const item = { type: 'imageView', id: 'view-1', path: '/repo/shot.png' }
    const request = parsed({
      item: { ...item, status: 'inProgress' },
      threadId: 't1',
    }, AgentProvider.CODEX)
    const result = parsed({
      item: { ...item, status: 'completed' },
      threadId: 't1',
    }, AgentProvider.CODEX)
    const fileImage = vi.fn(async () => ({ filePath: '/repo/shot.png', mimeType: 'image/png', data: PNG }))
    // One actions object serves both rows: it closes over `fileImage` alone.
    const images = testImageActions({
      files: { load: fileImage },
    })
    const sources = (role: 'request' | 'result') => testMessageSources({
      current: () => role === 'request'
        ? request
        : result,
      request: () => request,
      role: () => role,
      visibleRows: () => ({ request: true }),
      fileImages: images.files,
    })
    const category: MessageCategory = { kind: 'tool_use' }
    const { container } = render(() => [
      renderMessageContent(request.parentObject, {
        sources: sources('request'),
        images,
      }, category, AgentProvider.CODEX),
      renderMessageContent(result.parentObject, {
        sources: sources('result'),
        images,
      }, category, AgentProvider.CODEX),
    ])
    await waitFor(() => expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL))
    expect(container.querySelectorAll(`.${toolUseHeader}`)).toHaveLength(1)
    expect(fileImage).toHaveBeenCalledTimes(1)
    expect(fileImage).toHaveBeenCalledWith('/repo/shot.png')
  })
})

// ---------------------------------------------------------------------------
// ACP (OpenCode / Grok / Devin)
// ---------------------------------------------------------------------------

describe('an ACP tool_call_update with image content', () => {
  // Regression: `flattenAcpContent` kept a `{type:'content', content}` wrapper
  // only when the inner block was text, so every ACP image was dropped before
  // any renderer saw it.
  it('renders an image the agent nested under a content wrapper', () => {
    const toolUse = {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'tc-1',
      kind: 'execute',
      status: 'completed',
      content: [
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: PNG },
        },
      ],
    }
    const { container } = renderToolUse(AgentProvider.GROK_BUILD, toolUse, 'execute')
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
  })

  it('renders the text body and the image from the same update', () => {
    const toolUse = {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'tc-1',
      kind: 'read',
      status: 'completed',
      content: [
        {
          type: 'content',
          content: { type: 'text', text: 'read shot.png' },
        },
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: PNG },
        },
      ],
    }
    const { container } = renderToolUse(AgentProvider.GROK_BUILD, toolUse, 'read')
    expect(container.querySelector('img')).not.toBeNull()
    expect(container.textContent ?? '').toContain('read shot.png')
    expect(container.textContent ?? '').not.toContain('base64,')
  })
})

// ---------------------------------------------------------------------------
// Pi
// ---------------------------------------------------------------------------

describe('pi read on an image', () => {
  it('renders an img for the image content block', () => {
    const payload = {
      type: 'tool_execution_end',
      toolCallId: 'call-1',
      toolName: 'read',
      result: {
        content: [
          { type: 'image', data: PNG, mimeType: 'image/png' },
        ],
      },
    }
    const start = {
      type: 'tool_execution_start',
      toolCallId: 'call-1',
      toolName: 'read',
      args: { filePath: '/repo/shot.png' },
    }
    const { container } = renderToolResult(AgentProvider.PI, payload, {
      spanType: 'read',
      sources: testMessageSources({
        request: () => (parsed(start, AgentProvider.PI)),
      }),
    })
    expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL)
    expect(container.textContent ?? '').not.toContain('base64,')
  })
})

// ---------------------------------------------------------------------------
// Guardrails shared by every provider
// ---------------------------------------------------------------------------

describe('shared image guardrails', () => {
  // SVG DRAWS. Every consumer renders SVG inside an `<img>` element — inline
  // transcript previews via `data:` URLs in `ImageResultView`, and image tabs /
  // the file viewer via blob URLs in `PanZoomImage` — and `<img>` renders SVG
  // in secure static mode: no script, no external fetch. The file viewer
  // already drew on-disk SVGs the same way, so refusing an agent's cost the
  // diagram and bought nothing.
  it('draws an SVG, the same way the file viewer renders one off disk', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/svg+xml', data: 'PHN2Zy8+' },
        },
      ],
    ), { spanType: 'Read' })
    expect(container.querySelector('img')).not.toBeNull()
  })

  it('refuses a type no `<img>` can draw', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'application/pdf', data: 'JVBERi0=' },
        },
      ],
    ), { spanType: 'Read' })
    expect(container.querySelector('img')).toBeNull()
    expect(container.textContent ?? '').toContain('unsupported format')
  })

  it('reserves the intrinsic box by sniffing when the provider states no dimensions', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: {
            type: 'base64',
            media_type: 'image/png',
            data: pngBase64(640, 480),
          },
        },
      ],
    ), { spanType: 'Bash' })
    expect(container.querySelector('img')?.getAttribute('data-size-reserved')).toBe('1')
  })
})

// ---------------------------------------------------------------------------
// The row's own images — the order an image tab addresses by index
// ---------------------------------------------------------------------------

function imagesOf(provider: AgentProvider, parsedMessage: Record<string, unknown>, spanType?: string, toolUse?: Record<string, unknown>) {
  return providerRowImages(provider, parsedMessage, {
    ...(spanType !== undefined
      ? { spanType }
      : {}),
    ...(toolUse !== undefined
      ? {
          request: parsed(toolUse, provider),
        }
      : {}),
  })
}

describe('provider toolResultImages', () => {
  // A FAILED MCP call used to drop its whole content, images and all, because
  // the `error` string already carries the joined TEXT. Nothing else carries
  // the pixels, so a Playwright screenshot of the failure vanished from the
  // row -- and the row then showed fewer images than `toolResultImages`
  // numbers for that message, which is the index an open image tab addresses
  // by, permanently.
  it('claude keeps the images a failed MCP call returned, and the tab still numbers them', () => {
    const payload = claudeToolResult([
      { type: 'text', text: 'the tool failed' },
      { type: 'image', data: PNG, mimeType: 'image/png' },
    ], undefined, true)
    const { container } = renderToolResult(
      AgentProvider.CLAUDE_CODE,
      payload,
      { spanType: 'mcp__x__y' },
    )
    expect(container.querySelectorAll('img')).toHaveLength(1)
    expect(imagesOf(AgentProvider.CLAUDE_CODE, payload, 'mcp__x__y')).toHaveLength(1)
  })

  it('claude keeps wire order across mixed blocks', () => {
    const images = imagesOf(AgentProvider.CLAUDE_CODE, claudeToolResult([
      { type: 'image', data: 'first', mimeType: 'image/png' },
      { type: 'text', text: 'between' },
      { type: 'image', data: 'second', mimeType: 'image/png' },
    ]), 'mcp__x__y')
    expect(images.map(i => i.data)).toEqual(['first', 'second'])
  })

  it('claude prefers the structured tool_use_result, which alone carries dimensions', () => {
    const images = imagesOf(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        {
          type: 'image',
          source: { type: 'base64', media_type: 'image/png', data: PNG },
        },
      ],
      {
        type: 'image',
        file: {
          base64: PNG,
          type: 'image/png',
          dimensions: { displayWidth: 10, displayHeight: 20 },
        },
      },
    ), 'Read')
    expect(images).toEqual([
      {
        data: PNG,
        mimeType: 'image/png',
        dimensions: { width: 10, height: 20 },
      },
    ])
  })

  // The structured payload describes ONE image, so it can only stand in for the
  // blocks when the blocks are that same one. Letting it win here would drop the
  // second picture from the row AND shift every index an image tab addresses --
  // the invariant the whole reference scheme rests on.
  it('claude keeps every block when the result carries more images than the structured one', () => {
    const images = imagesOf(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        { type: 'image', data: 'first', mimeType: 'image/png' },
        { type: 'image', data: 'second', mimeType: 'image/png' },
      ],
      {
        type: 'image',
        file: {
          base64: PNG,
          type: 'image/png',
          dimensions: { displayWidth: 10, displayHeight: 20 },
        },
      },
    ), 'mcp__x__y')
    expect(images.map(i => i.data)).toEqual(['first', 'second'])
    expect(images.every(i => i.dimensions === undefined)).toBe(true)
  })

  // The zero-block case takes the same branch as the one-block case, so the
  // structured payload is still the answer: a Read on an image that sent no
  // content block at all is exactly what it describes.
  it('claude falls back to the structured payload when the blocks carry no image', () => {
    const images = imagesOf(AgentProvider.CLAUDE_CODE, claudeToolResult(
      [
        { type: 'text', text: 'no image here' },
      ],
      {
        type: 'image',
        file: { base64: PNG, type: 'image/png' },
      },
    ), 'Read')
    expect(images).toEqual([
      { data: PNG, mimeType: 'image/png' },
    ])
  })

  it('claude attaches the tool_use file path, which routes the click to the file itself', () => {
    const images = imagesOf(
      AgentProvider.CLAUDE_CODE,
      claudeToolResult([
        { type: 'image', data: PNG, mimeType: 'image/png' },
      ]),
      'Read',
      {
        type: 'assistant',
        message: {
          content: [
            {
              type: 'tool_use',
              id: 'r1',
              name: 'Read',
              input: { file_path: '/repo/shot.png' },
            },
          ],
        },
      },
    )
    expect(images[0]?.filePath).toBe('/repo/shot.png')
  })

  it('claude returns nothing for a message with no tool_result', () => {
    expect(imagesOf(AgentProvider.CLAUDE_CODE, {
      type: 'assistant',
      message: { content: [] },
    })).toEqual([])
    expect(imagesOf(AgentProvider.CLAUDE_CODE, {})).toEqual([])
  })

  it('an ACP update keeps wire order and falls back to the tool input path', () => {
    const images = imagesOf(AgentProvider.GROK_BUILD, {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'tc-1',
      kind: 'read',
      status: 'completed',
      rawInput: { path: '/repo/shot.png' },
      content: [
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: 'first' },
        },
        {
          type: 'content',
          content: { type: 'text', text: 'between' },
        },
        {
          type: 'content',
          content: {
            type: 'image',
            mimeType: 'image/png',
            data: 'second',
            uri: 'file:///repo/other.png',
          },
        },
      ],
    })
    expect(images.map(i => i.data)).toEqual(['first', 'second'])
    // The block's own `uri` wins over the tool input, because it states the
    // file THIS image came from when a tool returned several.
    expect(images.map(i => i.filePath)).toEqual(['/repo/shot.png', '/repo/other.png'])
  })

  // Every Codex item states its own status, and `item/completed` states `completed`.
  // A row whose frame says the call still runs carries no result and no picture --
  // invariant I1 -- so an item fixture that omits the word describes no answered call.
  it('codex reads each of its three image-bearing item shapes', () => {
    expect(imagesOf(AgentProvider.CODEX, {
      item: {
        type: 'imageGeneration',
        status: 'completed',
        result: PNG,
        savedPath: '/tmp/a.png',
      },
    }))
      .toEqual([
        { data: PNG, mimeType: 'image/png', filePath: '/tmp/a.png' },
      ])
    expect(imagesOf(AgentProvider.CODEX, {
      item: {
        type: 'mcpToolCall',
        status: 'completed',
        result: {
          content: [
            { type: 'image', data: PNG, mimeType: 'image/png' },
          ],
        },
      },
    }))
      .toEqual([
        { data: PNG, mimeType: 'image/png' },
      ])
    expect(imagesOf(AgentProvider.CODEX, {
      item: {
        type: 'dynamicToolCall',
        status: 'completed',
        contentItems: [
          { type: 'inputImage', imageUrl: PNG_DATA_URL },
        ],
      },
    }))
      .toEqual([
        { url: PNG_DATA_URL },
      ])
  })

  it('codex exposes imageView files through the common image resolver', () => {
    expect(imagesOf(AgentProvider.CODEX, {
      item: {
        type: 'imageView',
        id: 'v1',
        status: 'completed',
        path: '/repo/shot.png',
      },
    })).toEqual([
      { filePath: '/repo/shot.png' },
    ])
  })

  it('pi keeps wire order and takes the path from the paired start event', () => {
    const images = imagesOf(
      AgentProvider.PI,
      {
        type: 'tool_execution_end',
        toolCallId: 'c1',
        toolName: 'read',
        result: {
          content: [
            { type: 'text', text: 'between' },
            { type: 'image', data: 'first', mimeType: 'image/png' },
            { type: 'image', data: 'second', mimeType: 'image/png' },
          ],
        },
      },
      'read',
      {
        type: 'tool_execution_start',
        toolCallId: 'c1',
        toolName: 'read',
        args: { filePath: '/repo/shot.png' },
      },
    )
    expect(images.map(i => i.data)).toEqual(['first', 'second'])
    expect(images.every(i => i.filePath === '/repo/shot.png')).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// The clipboard and the scroll rail must not carry the base64
// ---------------------------------------------------------------------------

describe('claude tool-result toolbar with an image', () => {
  // Copying a `Read` on a screenshot used to put a megabyte of base64 on the
  // clipboard, because the copy text and the rendered body came from the same
  // Markdown-formatted join.
  it('copies the text beside the image, never the base64', () => {
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, claudeToolResult([
      { type: 'text', text: 'captured the page' },
      {
        type: 'image',
        source: { type: 'base64', media_type: 'image/png', data: PNG },
      },
    ]), { spanType: 'mcp__playwright__screenshot' })
    const copied = meta?.copyableContent() ?? ''
    expect(copied).toContain('captured the page')
    expect(copied).not.toContain('base64,')
  })

  it('offers nothing to copy for an image-only result', () => {
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, claudeToolResult([
      {
        type: 'image',
        source: { type: 'base64', media_type: 'image/png', data: PNG },
      },
    ]), { spanType: 'Read' })
    expect(meta?.copyableContent() ?? '').not.toContain('base64,')
  })
})

// ---------------------------------------------------------------------------
// Clicking an image
// ---------------------------------------------------------------------------

describe('opening a tool-result image', () => {
  it('reports the image index within the MESSAGE, not within the content items', () => {
    // The index is what an image tab addresses, and it must agree with
    // `toolResultImages`, which never sees the text blocks between the images.
    const onOpenImage = vi.fn()
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult([
      { type: 'text', text: 'first' },
      { type: 'image', data: PNG, mimeType: 'image/png' },
      { type: 'text', text: 'second' },
      { type: 'image', data: PNG, mimeType: 'image/png' },
    ]), {
      spanType: 'mcp__playwright__screenshot',
      images: testImageActions({ openImage: onOpenImage }),
    })

    const buttons = [
      ...container.querySelectorAll('button'),
    ].filter(b => b.querySelector('img'))
    expect(buttons).toHaveLength(2)
    buttons[1]?.click()
    expect(onOpenImage).toHaveBeenCalledWith(expect.objectContaining({ index: 1 }))
  })

  it('draws the image with no button when the host has no open handler', () => {
    const { container } = renderToolResult(AgentProvider.CLAUDE_CODE, claudeToolResult([
      { type: 'image', data: PNG, mimeType: 'image/png' },
    ]), {
      spanType: 'mcp__playwright__screenshot',
      images: testImageActions(),
    })

    // A button that does nothing would still take a tab stop.
    expect(container.querySelector('img')).not.toBeNull()
    expect(container.querySelector('button img')).toBeNull()
    expect(container.querySelector('[aria-label="Open image"]')).toBeNull()
  })

  it('reports the file path when the provider stated one, so the file itself opens', () => {
    const onOpenImage = vi.fn()
    const { container } = renderToolResult(
      AgentProvider.CLAUDE_CODE,
      claudeToolResult([
        { type: 'image', data: PNG, mimeType: 'image/png' },
      ]),
      {
        spanType: 'Read',
        images: testImageActions({ openImage: onOpenImage }),
        sources: testMessageSources({
          request: () => (parsed({
            type: 'assistant',
            message: {
              content: [
                {
                  type: 'tool_use',
                  id: 'r1',
                  name: 'Read',
                  input: { file_path: '/repo/shot.png' },
                },
              ],
            },
          })),
        }),
      },
    )
    container.querySelector('button')?.click()
    expect(onOpenImage).toHaveBeenCalledWith(expect.objectContaining({ index: 0, filePath: '/repo/shot.png' }))
  })

  it('titles the tab the way the row titles itself, not the raw tool name', () => {
    // The MCP body already holds the provider-computed "Server / tool" pair,
    // so the tab reads "Playwright · screenshot" rather than the span type's
    // `mcp__playwright__screenshot`.
    const onOpenImage = vi.fn()
    const { container } = renderToolResult(
      AgentProvider.CLAUDE_CODE,
      claudeToolResult([
        { type: 'image', data: PNG, mimeType: 'image/png' },
      ]),
      {
        spanType: 'mcp__playwright__screenshot',
        images: testImageActions({ openImage: onOpenImage }),
      },
    )
    container.querySelector('button')?.click()
    expect(onOpenImage).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'playwright · screenshot' }),
    )
  })

  it('lets an ACP row name the tab from its own description', () => {
    const onOpenImage = vi.fn()
    const toolUse = {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'tc-1',
      kind: 'execute',
      status: 'completed',
      rawInput: { description: 'Screenshot the login page' },
      content: [
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: PNG },
        },
      ],
    }
    const { container } = renderToolUse(AgentProvider.GROK_BUILD, toolUse, 'execute', {
      images: testImageActions({ openImage: onOpenImage }),
    })
    const imageButton = [
      ...container.querySelectorAll('button'),
    ].find(b => b.querySelector('img'))
    imageButton?.click()
    expect(onOpenImage).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'Screenshot the login page' }),
    )
  })

  it('leaves the title to the bubble when the renderer has no better name', () => {
    // A bare Claude tool result: the catch-all body knows only what the row
    // knows, so it says nothing and MessageBubble fills in the span type.
    const onOpenImage = vi.fn()
    const { container } = renderToolResult(
      AgentProvider.CLAUDE_CODE,
      claudeToolResult([
        { type: 'image', data: PNG, mimeType: 'image/png' },
      ]),
      {
        spanType: 'Bash',
        images: testImageActions({ openImage: onOpenImage }),
      },
    )
    container.querySelector('button')?.click()
    expect(onOpenImage).toHaveBeenCalledOnce()
    // The renderer states no title of its own: the key is absent rather than undefined,
    // which is the exact-optional spelling, and the bubble supplies the word.
    const opened = onOpenImage.mock.calls[0]?.[0]
    expect(opened).toBeDefined()
    expect(opened && 'title' in opened).toBe(false)
  })

  it('renders no button at all when the host offers no way to open one', () => {
    // A button that does nothing is worse than no button, and it would take a
    // tab stop on every image in the transcript.
    const { container } = renderToolResult(
      AgentProvider.CLAUDE_CODE,
      claudeToolResult([
        { type: 'image', data: PNG, mimeType: 'image/png' },
      ]),
      { spanType: 'Read' },
    )
    expect(container.querySelector('img')).not.toBeNull()
    expect(container.querySelector('button')).toBeNull()
  })

  it('reports the same index for an ACP image', () => {
    const onOpenImage = vi.fn()
    const toolUse = {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'tc-1',
      kind: 'read',
      status: 'completed',
      content: [
        {
          type: 'content',
          content: { type: 'text', text: 'read them' },
        },
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: PNG },
        },
        {
          type: 'content',
          content: { type: 'image', mimeType: 'image/png', data: PNG },
        },
      ],
    }
    const { container } = renderToolUse(AgentProvider.GROK_BUILD, toolUse, 'read', {
      images: testImageActions({ openImage: onOpenImage }),
    })
    // Scoped to the buttons that WRAP an image: the row also carries an
    // expand toggle, and picking by position would silently start asserting
    // about that one the day the header grows another control.
    const imageButtons = [
      ...container.querySelectorAll('button'),
    ].filter(b => b.querySelector('img'))
    expect(imageButtons).toHaveLength(2)
    imageButtons[1]?.click()
    expect(onOpenImage).toHaveBeenCalledWith(expect.objectContaining({ index: 1 }))
  })
})

describe('antigravity generic read_file on an image', () => {
  it('loads and renders a file-backed image instead of the binary notice text', async () => {
    const step = {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: {
          id: 'read-ag-img',
          name: 'read_file',
          argumentsJson: JSON.stringify({ Path: '/repo/shot.png' }),
        },
      },
      generic: {
        result: {
          result: 'Created At: 2026-12-20T22:56:44+09:00\nCompleted At: 2026-12-20T22:56:46+09:00\nShowing binary file of type image/png (MediaResolution=high)',
        },
      },
    }
    const resolved = parsed(step, AgentProvider.ANTIGRAVITY_CLI)
    const fileImage = vi.fn(async () => ({ filePath: '/repo/shot.png', mimeType: 'image/png', data: PNG }))
    const images = testImageActions({
      files: { load: fileImage },
    })
    const { container } = render(() => renderMessageContent(resolved.parentObject, {
      sources: testMessageSources({
        current: () => resolved,
        role: () => 'result',
        fileImages: images.files,
      }),
      images,
    }, { kind: 'tool_result' }, AgentProvider.ANTIGRAVITY_CLI))

    await waitFor(() => expect(container.querySelector('img')?.getAttribute('src')).toBe(PNG_DATA_URL))
    expect(fileImage).toHaveBeenCalledWith('/repo/shot.png')
    expect(container.textContent ?? '').not.toContain('Showing binary file')
    expect(container.textContent ?? '').not.toContain('[no output]')
  })
})
