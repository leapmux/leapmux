import type { GenericToolResult } from '../model/tools/generic'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { prettifyJson } from '~/lib/jsonFormat'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { createMessageUiState } from '../chatMessageUiState'
import { mcpToolCallDisplayName, parseMcpContentItem, parseMcpToolName } from '../model/mcpToolCall'
import { genericResultCollapsible, genericResultCopyable, GenericToolBody } from './genericToolCall'

it('gives an empty completed result visible content without inventing copyable output', () => {
  const { container } = render(() => <GenericToolBody request={{ args: {} }} result={{ content: [] }} status="completed" />)
  expect(container.textContent).toBe('[no output]')
})

it('preserves failed text blocks with the same formatting as an error field', () => {
  const { container } = render(() => (
    <GenericToolBody
      request={{ args: {} }}
      result={{
        content: [
          { type: 'text' as const, text: 'Access denied\n  Detail' },
        ],
      }}
      status="failed"
    />
  ))
  expect(container.querySelector('p')).toBeNull()
  expect(container.textContent).toBe('Access denied\n  Detail')
})

describe('mcpToolCallDisplayName', () => {
  it('returns "server / tool" when server is set', () => {
    expect(mcpToolCallDisplayName({ server: 'Tavily', tool: 'tavily_search' }))
      .toBe('Tavily / tavily_search')
  })

  it('returns just the tool when server is empty', () => {
    expect(mcpToolCallDisplayName({ server: '', tool: 'orphan' })).toBe('orphan')
  })
})

describe('parseMcpContentItem', () => {
  it('preserves the text of an embedded MCP resource', () => {
    expect(parseMcpContentItem({
      type: 'resource',
      resource: { uri: 'probe://note', mimeType: 'text/plain', text: 'Resource contents' },
    }))
      .toEqual({
        type: 'resource',
        uri: 'probe://note',
        mimeType: 'text/plain',
        text: 'Resource contents',
      })
  })

  it('parses text blocks', () => {
    expect(parseMcpContentItem({ type: 'text', text: 'hello' }))
      .toEqual({ type: 'text', text: 'hello' })
  })

  it('parses image blocks (mimeType + data)', () => {
    expect(parseMcpContentItem({ type: 'image', mimeType: 'image/png', data: 'base64...' }))
      .toEqual({
        type: 'image',
        source: { mimeType: 'image/png', data: 'base64...' },
      })
  })

  // urlOrData can hold a URL or base64 image data.
  // The raw MCP url field has separate image-reader coverage.
  it('parses image blocks (mimeType + urlOrData holding a URL)', () => {
    expect(parseMcpContentItem({ type: 'image', mimeType: 'image/png', urlOrData: 'https://example.com/x.png' }))
      .toEqual({
        type: 'image',
        source: { mimeType: 'image/png', url: 'https://example.com/x.png' },
      })
  })

  it('parses the Anthropic nested source shape, which Claude tool_results use', () => {
    expect(parseMcpContentItem({
      type: 'image',
      source: { type: 'base64', media_type: 'image/png', data: 'AAAA' },
    }))
      .toEqual({
        type: 'image',
        source: { mimeType: 'image/png', data: 'AAAA' },
      })
  })

  it('keeps an image block that carries no payload, so the row says so', () => {
    expect(parseMcpContentItem({ type: 'image', mimeType: 'image/png' }))
      .toEqual({
        type: 'image',
        source: { mimeType: 'image/png' },
      })
  })

  it('parses resource blocks', () => {
    expect(parseMcpContentItem({ type: 'resource', uri: 'file:///x', mimeType: 'text/plain' }))
      .toEqual({ type: 'resource', uri: 'file:///x', mimeType: 'text/plain' })
  })

  it('classifies unknown shapes as `unknown`', () => {
    expect(parseMcpContentItem({ type: 'audio', data: 'x' }))
      .toEqual({
        type: 'unknown',
        raw: { type: 'audio', data: 'x' },
      })
  })

  it('classifies primitives as `unknown`', () => {
    expect(parseMcpContentItem('plain string')).toEqual({ type: 'unknown', raw: 'plain string' })
    expect(parseMcpContentItem(null)).toEqual({ type: 'unknown', raw: null })
  })

  it('classifies text blocks without a string text field as `unknown`', () => {
    expect(parseMcpContentItem({ type: 'text' })).toEqual({
      type: 'unknown',
      raw: { type: 'text' },
    })
  })

  it('classifies resource blocks without a uri as `unknown`', () => {
    expect(parseMcpContentItem({ type: 'resource' })).toEqual({
      type: 'unknown',
      raw: { type: 'resource' },
    })
  })
})

describe('parseMcpToolName', () => {
  it('splits server and tool', () => {
    expect(parseMcpToolName('mcp__github__create_issue')).toEqual({ server: 'github', tool: 'create_issue' })
  })

  it('preserves further __ segments in the tool name', () => {
    expect(parseMcpToolName('mcp__github__search__repos')).toEqual({ server: 'github', tool: 'search__repos' })
  })

  it('returns null for missing parts', () => {
    expect(parseMcpToolName('mcp__')).toBeNull()
    expect(parseMcpToolName('mcp__github__')).toBeNull()
    expect(parseMcpToolName('mcp____echo')).toBeNull()
    expect(parseMcpToolName('Bash')).toBeNull()
    expect(parseMcpToolName('')).toBeNull()
  })
})

// A malformed generic result can omit its content array.
// The renderer must retain a visible response and must not throw.
describe('genericResultCollapsible', () => {
  it('reads a result with no content array without throwing', () => {
    expect(genericResultCollapsible({ output: 'Saved' } as never, '')).toBe(false)
  })

  it('reads a result with an empty content array without throwing', () => {
    expect(genericResultCollapsible({ content: [] }, '')).toBe(false)
  })
})

describe('GenericToolBody', () => {
  it('renders a result with no content array without throwing', () => {
    // A result without content draws the empty notice.
    // It must not throw.
    const { container } = render(() => <GenericToolBody request={{ args: {} }} result={{ output: 'Saved' } as never} status="completed" />)
    expect(container.textContent).toBe('[no output]')
  })

  it('scopes blockKeyPrefix per MCP content item so rich blocks keep independent UI state', async () => {
    const uiState = createMessageUiState({
      protectedIds: () => new Set(),
    })
    const diagram = '```mermaid\nflowchart LR\n  A --> B\n```'
    const { container } = render(() => (
      <GenericToolBody
        request={{ args: {} }}
        result={{
          content: [
            { type: 'text', text: diagram },
            { type: 'text', text: diagram },
          ],
        }}
        status="completed"
        context={{
          getBlockUiState: key => uiState.getBlockUiState('mcp-msg', key),
          setBlockUiState: (key, val, opts) => uiState.setBlockUiState('mcp-msg', key, val, opts),
        }}
      />
    ))
    await settleWorkerReplies()

    const cards = container.querySelectorAll('[data-mermaid-card]')
    expect(cards).toHaveLength(2)
    const firstSource = Array.from(cards[0]!.querySelectorAll('[role="radio"]'))
      .find(el => el.textContent === 'Source') as HTMLElement
    fireEvent.click(firstSource)

    expect(cards[0]!.querySelector('[data-mermaid-block] svg')).toBeNull()
    expect(cards[1]!.querySelector('[data-mermaid-block] svg')).not.toBeNull()
  })
})

describe('GenericToolBody unknown content', () => {
  it('formats an unknown content block once for the body, its collapse test and Copy', () => {
    // The formatter reads the getter once per format, so the count is the number of formats.
    let formats = 0
    const raw = {
      get payload(): string {
        formats++
        return 'opaque-block'
      },
    }
    const result: GenericToolResult = {
      content: [
        { type: 'unknown', raw },
      ],
    }
    const [expanded, setExpanded] = createSignal(false)
    const { container } = render(() => <GenericToolBody request={{ args: {} }} result={result} status="completed" expanded={expanded} />)
    setExpanded(true)

    expect(container.textContent).toContain('opaque-block')
    expect(genericResultCollapsible(result, '')).toBe(false)
    expect(genericResultCopyable(result)).toBe(prettifyJson({ payload: 'opaque-block' }))
    expect(formats).toBe(1)
  })
})

describe('GenericToolBody output ownership', () => {
  const metadataJson = '{"calls":[{"args":"native-output-marker"}],"count":0}'

  it('puts execution metadata before actual output and preserves original Copy order', async () => {
    const result = {
      content: [
        { type: 'text' as const, text: 'native-output-marker' },
      ],
      structuredJson: metadataJson,
      structuredJsonRole: 'metadata' as const,
    }
    const { container } = render(() => (
      <GenericToolBody
        request={{
          args: { code: 'native-output-marker' },
        }}
        result={result}
        status="completed"
        expanded={() => true}
      />
    ))
    await settleWorkerReplies()
    const outputs = container.querySelectorAll('[data-tool-output-preview]')
    expect(outputs).toHaveLength(1)
    expect(outputs[0]?.textContent).toBe('native-output-marker')
    // The metadata text holds the output marker too, so compare element positions, not text offsets.
    const metadataBlock = [
      ...container.querySelectorAll('div'),
    ].find(element => element.textContent === metadataJson)
    if (!metadataBlock || !outputs[0])
      throw new Error('The ownership fixture requires its metadata block and its output block.')
    expect(metadataBlock.compareDocumentPosition(outputs[0]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(genericResultCopyable(result)).toBe(`native-output-marker\n\n${metadataJson}`)
  })

  it('keeps genuine structured output after returned content blocks', async () => {
    const result = {
      content: [
        { type: 'text' as const, text: 'returned text' },
      ],
      structuredJson: '{"count":0}',
    }
    const { container } = render(() => <GenericToolBody request={{ args: {} }} result={result} status="completed" />)
    await settleWorkerReplies()
    expect([
      ...container.querySelectorAll('[data-tool-output-preview]'),
    ].map(element => element.textContent)).toEqual(['returned text', '{"count":0}'])
    expect(genericResultCopyable(result)).toBe('returned text\n\n{"count":0}')
  })

  it.each([undefined, 'metadata'] as const)('updates structured JSON with role %s when the result changes', (structuredJsonRole) => {
    const role = structuredJsonRole !== undefined
      ? { structuredJsonRole }
      : {}
    const [result, setResult] = createSignal<GenericToolResult>({ content: [], structuredJson: '{"count":0}', ...role })
    const { container } = render(() => <GenericToolBody request={{ args: {} }} result={result()} status="completed" />)
    expect(container.textContent).toContain('{"count":0}')
    setResult({ content: [], structuredJson: '{"count":1}', ...role })
    expect(container.textContent).toContain('{"count":1}')
    expect(container.textContent).not.toContain('{"count":0}')
  })

  it('cannot certify arguments or explicit structured metadata when output is absent', () => {
    const result = { content: [], structuredJson: metadataJson, structuredJsonRole: 'metadata' as const }
    const { container } = render(() => (
      <GenericToolBody
        request={{
          args: { text: 'native-output-marker' },
        }}
        result={result}
        status="completed"
        expanded={() => true}
      />
    ))
    expect(container.textContent).toContain('native-output-marker')
    expect(container.querySelector('[data-tool-output-preview]')).toBeNull()
    expect(genericResultCopyable(result)).toBe(metadataJson)
  })

  it.each([
    '0',
    'false',
    'null',
    '""',
    '{"nullable":null,"count":0,"enabled":false}',
  ])('owns a genuine structured-only result %s', (structuredJson) => {
    const result = { content: [], structuredJson }
    const { container } = render(() => (
      <GenericToolBody
        request={{
          args: { text: structuredJson },
        }}
        result={result}
        status="completed"
        expanded={() => true}
      />
    ))
    const outputs = container.querySelectorAll('[data-tool-output-preview]')
    expect(outputs).toHaveLength(1)
    expect(outputs[0]?.textContent).toBe(structuredJson)
    expect(genericResultCopyable(result)).toBe(structuredJson)
  })

  it('owns actual resource text and error output without owning the resource URI or headings', () => {
    const { container } = render(() => (
      <GenericToolBody
        request={{ args: {} }}
        result={{
          content: [
            { type: 'resource', uri: 'probe://native-output-marker', text: 'returned resource' },
          ],
          error: 'returned error',
        }}
        status="failed"
      />
    ))
    expect([
      ...container.querySelectorAll('[data-tool-output-preview]'),
    ].map(element => element.textContent)).toEqual(['returned resource', 'returned error'])
    expect(container.textContent).toContain('probe://native-output-marker')
  })

  it('does not invent output ownership for an empty completed result', () => {
    const { container } = render(() => (
      <GenericToolBody
        request={{
          args: { text: 'argument-only-marker' },
        }}
        result={{ content: [] }}
        status="completed"
      />
    ))
    expect(container.textContent).toContain('[no output]')
    expect(container.querySelector('[data-tool-output-preview]')).toBeNull()
  })
})
