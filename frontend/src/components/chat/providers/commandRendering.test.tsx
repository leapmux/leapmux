import type { MessageBubbleHost } from '../MessageBubble'
import type { MessageCategory } from '../messageClassifier'
import type { PreparedMessage } from '../rowPreparation'
import type { ParsedMessageContent } from '~/lib/messageParser'
import type { MessageContentRenderContext } from '~/test-support/messageContentRenderer'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { MIMO_TOOL, MIMO_TOOL_STATUS } from '~/generated/contracts/mimo-protocol'
import { AgentChatMessageSchema, AgentProvider, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { _resetTokenCache } from '~/lib/tokenCache'
import { copilotToolComplete } from '~/test-support/copilotFixtures'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { kimiConversationToolRecord } from '~/test-support/kimiFixtures'
import { testMessageSources } from '~/test-support/messageRenderSources'
import { toolFrame } from '~/test-support/mimoFixtures'
import { providerToolMeta } from '~/test-support/toolCallFixture'
import { MessageBubble } from '../MessageBubble'
import { commandInputCollapsed, toolInputSummary } from '../toolStyles.css'
import { openCodeToolPart } from './opencode/toolResults.fixtures'
import { providerFor, resolveMessageForRendering } from './registry'
import { input } from './testUtils'
import './index'
import './claude/plugin'
import './codex/plugin'
import './opencode/plugin'
import './pi/plugin'

const normalizedCommandBodyCalls = vi.hoisted(() => vi.fn())
const renderAnsiCalls = vi.hoisted(() => vi.fn())

vi.mock('~/lib/renderAnsi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/renderAnsi')>()
  return {
    ...actual,
    renderAnsi: (text: string) => {
      renderAnsiCalls(text)
      return actual.renderAnsi(text)
    },
  }
})

vi.mock('~/lib/normalizeProgressOutput', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/normalizeProgressOutput')>()
  return {
    ...actual,
    normalizedCommandBody: (text: string) => {
      normalizedCommandBodyCalls(text)
      return actual.normalizedCommandBody(text)
    },
  }
})

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    diffView: () => 'unified',
    expandAgentThoughts: () => true,
  }),
}))

const { renderMessageContent } = await import('~/test-support/messageContentRenderer')
const { createMessageRenderCacheStore } = await import('../messageRenderCache')
const { CommandHighlightHtml } = await import('../syntaxHighlight')
const { COMMAND_INPUT_HIGHLIGHT_CHAR_LIMIT } = await import('../chatHeightShared')
const { CollapsibleContent } = await import('../results/CollapsibleContent')
const { CommandInputBody, CommandInputSummary } = await import('../results/multiLineCommandBody')

// Several tests tokenize the same command, and a cached answer sends no request
// to the highlight worker.
beforeEach(() => {
  _resetTokenCache()
})

/** The language and the code of each tokenize request that reaches the highlight worker from now on. */
function recordTokenizeRequests(): () => Array<[string, string]> {
  const requests = recordWorkerRequests('lib/highlightWorker.ts')
  return () => requests.map(({ lang, code }) => [lang, code])
}

/**
 * Render one Pi tool row through the dispatcher, the way a mounted row does.
 *
 * The payload arrives as a PROPS object. A case that drives it from a signal gives
 * a getter, which is how Solid hands a reactive value to a function: the overflow
 * guard below changes the command while the row is expanded, and the row must
 * re-measure.
 */
function renderPiToolRow(props: { payload: Record<string, unknown> }) {
  const plugin = providerFor(AgentProvider.PI)!
  const parsed = () => props.payload
  // The fragment is load-bearing. `render(fn)` CALLS `fn` once and inserts the result,
  // so a bare call would freeze the row at its first payload; the JSX compiler wraps an
  // expression inside a fragment in a memo, which is the same reactive shape
  // `MessageBubble` gives the dispatcher in production.
  return render(() => <>{renderMessageContent(parsed(), undefined, plugin?.transcript.classify(input(parsed())), AgentProvider.PI)}</>)
}

describe('pi command syntax', () => {
  it('uses PowerShell syntax for the PowerShell tool', async () => {
    const tokenized = recordTokenizeRequests()
    const command = 'Get-ChildItem -Path .'
    renderPiToolRow({
      payload: {
        type: 'tool_execution_start',
        toolName: 'powershell',
        toolCallId: 'ps',
        args: { command },
      },
    })
    await settleWorkerReplies()
    expect(tokenized()).toContainEqual(['powershell', command])
  })
})

function renderClaudeToolResult(parsed: Record<string, unknown>, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_result' }
  const result = renderMessageContent(parsed, context, category, AgentProvider.CLAUDE_CODE)
  return render(() => result)
}

/**
 * Render one Claude tool_use row through the dispatcher, the way a mounted row does.
 *
 * The arguments arrive as a PROPS object, for the reason `renderPiToolRow` above
 * gives, and the fragment is load-bearing for the reason it gives too.
 */
function renderClaudeToolUse(
  toolName: string,
  props: { input: Record<string, unknown> },
  context?: MessageContentRenderContext,
) {
  const args = () => props.input
  const toolUse = () => ({
    type: 'tool_use',
    id: 'toolu_1',
    name: toolName,
    input: args(),
  })
  const parsed = () => ({
    type: 'assistant',
    message: {
      role: 'assistant',
      content: [
        toolUse(),
      ],
    },
  })
  const category = (): MessageCategory => ({ kind: 'tool_use' })
  return render(() => <>{renderMessageContent(parsed(), context, category(), AgentProvider.CLAUDE_CODE)}</>)
}

function makeBashResult(toolUseResult: Record<string, unknown> | undefined, content: string, isError = false) {
  return {
    type: 'user',
    message: {
      role: 'user',
      content: [
        {
          type: 'tool_result',
          tool_use_id: 'r1',
          content,
          is_error: isError,
        },
      ],
    },
    ...(toolUseResult
      ? { tool_use_result: toolUseResult }
      : {}),
  }
}

function renderCodexItem(item: Record<string, unknown>, context?: MessageContentRenderContext) {
  const parsed = { item, threadId: 't1', turnId: 'r1' }
  const category: MessageCategory = { kind: 'tool_use' }
  return render(() => <>{renderMessageContent(parsed, context, category, AgentProvider.CODEX)}</>)
}

function renderCodexMessageBubble(item: Record<string, unknown>, host?: MessageBubbleHost, opts: { premeasureMode?: boolean } = {}) {
  const parsed = { item, threadId: 't1', turnId: 'r1' }
  const message = create(AgentChatMessageSchema, {
    id: 'cmd-msg',
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify(parsed)),
    seq: 1n,
    createdAt: 'T',
    agentProvider: AgentProvider.CODEX,
    spanId: 'cmd-span',
    spanType: String(item.type ?? ''),
  })
  // The prepared row ChatView would have supplied, stated rather than derived: this
  // fixture carries no `item.id`, so Codex's own classifier calls it `unknown`, and
  // these cases are about the mounted row's toolbar rather than the classification.
  const content: ParsedMessageContent = {
    rawText: JSON.stringify(parsed),
    topLevel: parsed,
    parentObject: parsed,
    wrapper: null,
  }
  const prepared: PreparedMessage = {
    compactionStartOnly: false,
    message,
    original: content,
    resolved: resolveMessageForRendering(content, AgentProvider.CODEX),
    category: { kind: 'tool_use' },
  }
  return render(() => (
    <MessageBubble
      message={message}
      prepared={prepared}
      {...(host !== undefined
        ? { host }
        : {})}
      {...(opts.premeasureMode !== undefined
        ? { premeasureMode: opts.premeasureMode }
        : {})}
    />
  ))
}

function renderKiloUpdate(toolUse: Record<string, unknown>, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_use' }
  const result = renderMessageContent(toolUse, context, category, AgentProvider.KILO)
  return render(() => result)
}

function mockCollapsedCommandOverflow() {
  let scrollHeight = 96
  let clientHeight = 58
  const scroll = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(() => scrollHeight)
  const client = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(() => clientHeight)
  return {
    fit: () => {
      scrollHeight = 24
      clientHeight = 58
    },
    restore: () => {
      scroll.mockRestore()
      client.mockRestore()
    },
  }
}

async function settleCommandOverflowMeasure(): Promise<void> {
  if (typeof requestAnimationFrame === 'function')
    await new Promise(resolve => requestAnimationFrame(resolve))
  await new Promise(resolve => setTimeout(resolve, 0))
  await Promise.resolve()
}

/** One Kilo execute request, reactively, through the plugin the app renders with. */
/**
 * Render one Kilo execute row through the dispatcher, the way a mounted row does.
 *
 * The arguments arrive as a PROPS object rather than a thunk. A case that drives
 * them from a signal gives a getter, which is how Solid hands a reactive value to
 * a function -- and the overflow guard below does exactly that: it changes the
 * command while the row is expanded, and the row must re-measure.
 */
function renderKiloUpdateCommand(props: { rawInput: Record<string, unknown> }) {
  const args = () => props.rawInput
  const category = { kind: 'tool_use' } as MessageCategory
  const parsed = () => input({
    sessionUpdate: 'tool_call',
    toolCallId: 'acp-1',
    status: 'pending',
    kind: 'execute',
    title: 'Run command',
    rawInput: args(),
  })
  return render(() => (
    <>
      {renderMessageContent(parsed(), {
        sources: testMessageSources({ current: parsed }),
      }, category, AgentProvider.KILO)}
    </>
  ))
}

function showFullCommandButton(container: HTMLElement): HTMLButtonElement | null {
  return container.querySelector('[aria-label="Show full command"]')
}

describe('canonical command status label across providers', () => {
  it('claude Bash with isError but no exit code renders "Error"', () => {
    const parsed = makeBashResult({ tool_name: 'Bash', stdout: '', stderr: 'oh no' }, '', true)
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    expect(container.textContent ?? '').toContain('Error')
    expect(container.textContent ?? '').not.toContain('exit')
  })

  it('codex commandExecution with exit 5 renders "Error (exit 5)"', () => {
    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'false',
      aggregatedOutput: 'failed',
      exitCode: 5,
      status: 'completed',
    })
    expect(container.textContent ?? '').toContain('Error (exit 5)')
  })

  it('renders "Error (exit 5)" for a Kilo execute with exit 5', () => {
    const { container } = renderKiloUpdate({
      sessionUpdate: 'tool_call_update',
      kind: 'execute',
      status: 'completed',
      title: 'Run something',
      rawInput: { command: 'false' },
      rawOutput: {
        metadata: { exit: 5 },
      },
      content: [
        {
          type: 'content',
          content: { text: 'failed' },
        },
      ],
    })
    expect(container.textContent ?? '').toContain('Error (exit 5)')
  })

  it('shows a Terminal badge for a Kilo execute with terminal content block', () => {
    const { container } = renderKiloUpdate({
      sessionUpdate: 'tool_call_update',
      kind: 'execute',
      status: 'completed',
      title: 'Run something',
      rawInput: { command: 'echo hi' },
      rawOutput: {
        metadata: { exit: 0 },
      },
      content: [
        { type: 'terminal', terminalId: 'term_abc123' },
        {
          type: 'content',
          content: { text: 'hi\n' },
        },
      ],
    })
    expect(container.textContent ?? '').toContain('Terminal term_abc123')
    expect(container.textContent ?? '').toContain('hi')
  })

  it('uses the shared result expansion state for ACP command output', () => {
    const output = Array.from({ length: 8 }, (_, i) => `output line ${i + 1}`).join('\n')
    const [expanded, setExpanded] = createSignal(false)

    const { container } = renderKiloUpdate({
      sessionUpdate: 'tool_call_update',
      kind: 'execute',
      status: 'completed',
      title: 'Run verbose command',
      rawInput: { command: 'echo verbose' },
      rawOutput: {
        metadata: { exit: 0 },
      },
      content: [
        {
          type: 'content',
          content: { text: output },
        },
      ],
    }, {
      getMessageUiState: key => key === 'tool-result-expanded'
        ? expanded()
        : undefined,
      setMessageUiState: (key, value) => {
        if (key === 'tool-result-expanded')
          setExpanded(value)
      },
    })

    expect(container.textContent ?? '').toContain('output line 1')
    expect(container.textContent ?? '').not.toContain('output line 8')

    const expandButton = container.querySelector('.lucide-unfold-vertical')?.closest('button')
    expect(expandButton).not.toBeNull()
    fireEvent.click(expandButton!)

    expect(container.textContent ?? '').toContain('output line 8')
  })
})

describe('command summary syntax highlighting selection stability', () => {
  it('renders collapsed command summaries from the full command text', async () => {
    const command = [
      'printf first-line',
      'printf second-line',
      'printf third-line',
      'printf fourth-line',
    ].join('\n')

    const { container } = render(() => (
      <CommandInputSummary
        collapsed
        command={command}
        context={{}}
      />
    ))

    await Promise.resolve()

    expect(container.textContent).toContain('printf first-line')
    expect(container.textContent).toContain('printf fourth-line')
    expect(container.querySelector('[data-command-input-collapsed]')).not.toBeNull()
  })

  it('trims leading blank lines only in collapsed command summaries', async () => {
    const { container } = render(() => (
      <CommandInputSummary
        collapsed
        command={'\n\n  \necho real-command'}
        context={{}}
      />
    ))

    await Promise.resolve()

    expect(container.textContent?.startsWith('echo real-command')).toBe(true)
  })

  it('marks collapsed command summaries as overflowing only when the rendered block is clipped', async () => {
    const scrollHeight = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get')
    const clientHeight = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get')
    try {
      scrollHeight.mockReturnValue(48)
      clientHeight.mockReturnValue(58)
      const fitting = render(() => (
        <CommandInputSummary
          collapsed
          command="echo short"
          context={{}}
        />
      ))
      await new Promise(resolve => setTimeout(resolve, 0))
      expect(fitting.container.querySelector('[data-command-input-overflowing]')).toBeNull()
      fitting.unmount()

      scrollHeight.mockReturnValue(96)
      clientHeight.mockReturnValue(58)
      const overflowing = render(() => (
        <CommandInputSummary
          collapsed
          command={'echo one\necho two\necho three\necho four'}
          context={{}}
        />
      ))
      await new Promise(resolve => setTimeout(resolve, 0))
      expect(overflowing.container.querySelector('[data-command-input-overflowing]')).not.toBeNull()
      overflowing.unmount()
    }
    finally {
      scrollHeight.mockRestore()
      clientHeight.mockRestore()
    }
  })

  it('measures collapsed command overflow during premeasure', async () => {
    const scrollHeight = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get')
    const clientHeight = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get')
    try {
      scrollHeight.mockReturnValue(96)
      clientHeight.mockReturnValue(58)
      const { container } = render(() => (
        <CommandInputSummary
          collapsed
          command={'echo one\necho two\necho three\necho four'}
          context={{ premeasureMode: true }}
        />
      ))
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(container.querySelector('[data-command-input-overflowing]')).not.toBeNull()
    }
    finally {
      scrollHeight.mockRestore()
      clientHeight.mockRestore()
    }
  })

  it('does not tokenize command input over the command highlight limit', async () => {
    const tokenized = recordTokenizeRequests()
    const command = `git diff -- ${'frontend/src/components/chat/messageRenderers.tsx '.repeat(Math.ceil(COMMAND_INPUT_HIGHLIGHT_CHAR_LIMIT / 50) + 1)}`

    const { container } = render(() => (
      <CommandInputBody
        command={command}
        context={{}}
      />
    ))

    await Promise.resolve()

    expect(container.textContent).toContain('git diff --')
    expect(command.length).toBeGreaterThan(COMMAND_INPUT_HIGHLIGHT_CHAR_LIMIT)
    expect(tokenized()).toEqual([])
    expect(container.querySelector('span[data-syntax-token]')).toBeNull()
  })

  it('renders command input as plain text while syntax highlighting is paused', async () => {
    const tokenized = recordTokenizeRequests()

    const { container } = render(() => (
      <CommandHighlightHtml
        class="summary"
        code="echo paused"
        context={{
          syntaxHighlightingPaused: () => true,
        }}
      />
    ))

    await Promise.resolve()

    expect(container.textContent).toContain('echo paused')
    expect(tokenized()).toEqual([])
  })

  it('defers an in-flight command tokenization that lands while paused, then applies it on resume (no re-dispatch)', async () => {
    // A worker tokenization dispatched while UNpaused that resolves AFTER a scroll-pause
    // came up is STASHED and applied once the pause lifts -- not discarded and recomputed.
    // (A pause re-runs the dispatch effect; the hook keeps the in-flight dispatch live and
    // stashes its result rather than cancel + re-dispatch the same work.)
    const tokenized = recordTokenizeRequests()
    const replies = holdWorkerReplies('lib/highlightWorker.ts')
    const [paused, setPaused] = createSignal(false)
    const { container } = render(() => (
      <CommandHighlightHtml
        class="summary"
        code="echo paused"
        context={{
          syntaxHighlightingPaused: paused,
        }}
      />
    ))

    expect(tokenized()).toEqual([
      ['bash', 'echo paused'],
    ])

    // Pause, then the in-flight worker resolves WHILE paused: stashed, not yet applied.
    setPaused(true)
    await replies.release()

    expect(container.querySelector('span[data-syntax-token]')).toBeNull()

    // Resume: the STASHED result is applied, with no second worker dispatch.
    setPaused(false)
    await settleWorkerReplies()

    expect(container.querySelector('span[data-syntax-token]')?.textContent?.trim()).toBe('echo')
    expect(tokenized()).toHaveLength(1)
  })

  it('tokenizes command input after an initially active text selection clears', async () => {
    const tokenized = recordTokenizeRequests()
    const [selectionActive, setSelectionActive] = createSignal(true)

    render(() => (
      <CommandHighlightHtml
        class="summary"
        code="echo selected"
        context={{ textSelectionActive: selectionActive }}
      />
    ))

    await settleWorkerReplies()
    expect(tokenized()).toEqual([])

    setSelectionActive(false)

    expect(tokenized()).toEqual([
      ['bash', 'echo selected'],
    ])
  })

  it('expands the command summary in place, clipping and unclipping one area', async () => {
    const dims = mockCollapsedCommandOverflow()
    try {
      const { container } = renderClaudeToolUse('Bash', {
        input: { command: 'echo one\necho two\necho three\necho four' },
      })
      await settleCommandOverflowMeasure()

      const button = showFullCommandButton(container)
      expect(button).not.toBeNull()
      const summary = container.querySelector(`.${toolInputSummary}`)
      expect(summary).not.toBeNull()
      expect(summary!.classList.contains(commandInputCollapsed)).toBe(true)

      fireEvent.click(button!)
      await settleCommandOverflowMeasure()

      // The SAME summary stays mounted -- now un-clipped -- and no second command
      // body appears beside it: expanding un-clips the area the collapsed row
      // showed, the way a result's expand un-clips its output.
      const expanded = container.querySelector(`.${toolInputSummary}`)
      expect(expanded).not.toBeNull()
      expect(expanded!.classList.contains(commandInputCollapsed)).toBe(false)
      expect(container.textContent ?? '').toContain('echo four')
    }
    finally {
      dims.restore()
    }
  })

  it('a paired Bash result draws the output alone, never the command again', () => {
    const request = input({
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'r1',
            name: 'Bash',
            input: { command: 'printf pair-only-marker', description: 'Say it' },
          },
        ],
      },
    })
    const result = input(makeBashResult({ tool_name: 'Bash', stdout: 'the output words' }, 'the output words'))
    const { container } = render(() => [
      renderMessageContent(request, {
        sources: testMessageSources({
          current: () => request,
          role: () => 'request',
          visibleRows: () => ({ request: true }),
        }),
      }, { kind: 'tool_use' }, AgentProvider.CLAUDE_CODE),
      renderMessageContent(result, {
        sources: testMessageSources({
          current: () => result,
          request: () => request,
          role: () => 'result',
          visibleRows: () => ({ request: true }),
        }),
      }, { kind: 'tool_result' }, AgentProvider.CLAUDE_CODE),
    ])
    // The request states the command. The completing row states what it answered.
    expect(container.textContent ?? '').toContain('the output words')
    expect((container.textContent ?? '').match(/pair-only-marker/g)).toHaveLength(1)
  })

  it('shows the full-command affordance when a short Claude Bash summary overflows after wrapping', async () => {
    const scrollHeight = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get')
    const clientHeight = vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get')
    try {
      scrollHeight.mockReturnValue(96)
      clientHeight.mockReturnValue(58)

      const { container } = renderClaudeToolUse('Bash', {
        input: { command: 'echo short but visually wrapped' },
      })
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(container.querySelector('[aria-label="Show full command"]')).not.toBeNull()
    }
    finally {
      scrollHeight.mockRestore()
      clientHeight.mockRestore()
    }
  })

  it('clears stale Claude Bash overflow when the command changes while expanded', async () => {
    const dims = mockCollapsedCommandOverflow()
    try {
      const [command, setCommand] = createSignal('echo short but visually wrapped')
      const { container } = renderClaudeToolUse('Bash', {
        get input() {
          return {
            command: command(),
          }
        },
      })
      await settleCommandOverflowMeasure()
      expect(showFullCommandButton(container)).not.toBeNull()

      fireEvent.click(showFullCommandButton(container)!)
      dims.fit()
      setCommand('pwd')
      await settleCommandOverflowMeasure()

      expect(showFullCommandButton(container)).toBeNull()
      expect(container.textContent ?? '').toContain('pwd')
    }
    finally {
      dims.restore()
    }
  })

  it('clears stale Pi Bash overflow when the command changes while expanded', async () => {
    const dims = mockCollapsedCommandOverflow()
    try {
      const [command, setCommand] = createSignal('echo short but visually wrapped')
      const { container } = renderPiToolRow({
        get payload() {
          return {
            type: 'tool_execution_start',
            toolCallId: 'call_bash_1',
            toolName: 'bash',
            args: {
              command: command(),
            },
          }
        },
      })
      await settleCommandOverflowMeasure()
      expect(showFullCommandButton(container)).not.toBeNull()

      fireEvent.click(showFullCommandButton(container)!)
      dims.fit()
      setCommand('pwd')
      await settleCommandOverflowMeasure()

      expect(showFullCommandButton(container)).toBeNull()
      expect(container.textContent ?? '').toContain('pwd')
    }
    finally {
      dims.restore()
    }
  })

  it('clears stale ACP execute overflow when the command changes while expanded', async () => {
    const dims = mockCollapsedCommandOverflow()
    try {
      const [command, setCommand] = createSignal('echo short but visually wrapped')
      const { container } = renderKiloUpdateCommand({
        get rawInput() {
          return {
            command: command(),
          }
        },
      })
      await settleCommandOverflowMeasure()
      expect(showFullCommandButton(container)).not.toBeNull()

      fireEvent.click(showFullCommandButton(container)!)
      dims.fit()
      setCommand('pwd')
      await settleCommandOverflowMeasure()

      expect(showFullCommandButton(container)).toBeNull()
      expect(container.textContent ?? '').toContain('pwd')
    }
    finally {
      dims.restore()
    }
  })

  it('tokenizes command input asynchronously when syntax highlighting is allowed', async () => {
    const tokenized = recordTokenizeRequests()

    const { container } = render(() => (
      <CommandHighlightHtml
        class="summary"
        code="echo highlighted"
        context={{}}
      />
    ))

    expect(container.querySelector('span[data-syntax-token]')).toBeNull()
    await settleWorkerReplies()

    expect(container.textContent).toContain('echo highlighted')
    expect(tokenized()).toEqual([
      ['bash', 'echo highlighted'],
    ])
    const token = container.querySelector('span[data-syntax-token]') as HTMLElement | null
    expect(token?.textContent?.trim()).toBe('echo')
    // The token's style rides in its shared class (see syntaxStyleClass), not an inline style.
    expect(token?.className).toMatch(/^hl-/)
    expect(token?.getAttribute('style')).toBeNull()
  })

  it('does not rewrite highlighted command DOM when syntax highlighting is paused', async () => {
    const [paused, setPaused] = createSignal(false)
    const cache = createMessageRenderCacheStore().forRow('command-summary')
    const { container } = render(() => (
      <CommandHighlightHtml
        class="summary"
        code="echo hello"
        context={{
          renderCache: cache,
          syntaxHighlightingPaused: paused,
        }}
      />
    ))
    await settleWorkerReplies()
    const summary = container.querySelector('.summary')!
    expect(summary.querySelector('span[data-syntax-token]')?.textContent?.trim()).toBe('echo')
    const records: MutationRecord[] = []
    const observer = new MutationObserver(mutations => records.push(...mutations))
    observer.observe(summary, { childList: true, subtree: true, characterData: true })

    setPaused(true)
    await settleWorkerReplies()
    observer.disconnect()

    expect(records).toHaveLength(0)
    expect(summary.textContent).toContain('echo hello')
  })

  it('keeps highlighted ANSI output when text selection becomes active', async () => {
    renderAnsiCalls.mockClear()
    const [selectionActive, setSelectionActive] = createSignal(false)
    const cache = createMessageRenderCacheStore().forRow('ansi-selection')
    const { container } = render(() => (
      <CollapsibleContent
        kind="ansi-or-pre"
        text={'\x1B[31mred\x1B[0m'}
        isCollapsed={false}
        context={{
          renderCache: cache,
          textSelectionActive: selectionActive,
        }}
      />
    ))

    expect(container.querySelector('pre.highlights')).not.toBeNull()
    renderAnsiCalls.mockClear()

    setSelectionActive(true)
    await Promise.resolve()

    expect(container.querySelector('pre.highlights')).not.toBeNull()
    expect(renderAnsiCalls).not.toHaveBeenCalled()
  })
})

describe('command result scroll-critical rendering', () => {
  it('keeps completed Codex command output mounted while syntax highlighting is paused', () => {
    normalizedCommandBodyCalls.mockClear()

    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'printf expensive-output',
      aggregatedOutput: 'expensive-output\nline 2\nline 3\nline 4',
      exitCode: 0,
      status: 'completed',
    }, {
      syntaxHighlightingPaused: () => true,
    })

    const text = container.textContent ?? ''
    expect(container.querySelector('[data-command-result-deferred]')).toBeNull()
    expect(text).toContain('expensive-output')
    expect(text).not.toContain('Command output deferred while scrolling')
    expect(normalizedCommandBodyCalls).toHaveBeenCalled()
  })

  it('keeps completed Codex command output mounted while text selection is active', () => {
    normalizedCommandBodyCalls.mockClear()

    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'printf selected-output',
      aggregatedOutput: 'selected-output\nline 2\nline 3\nline 4',
      exitCode: 0,
      status: 'completed',
    }, {
      syntaxHighlightingPaused: () => true,
      textSelectionActive: () => true,
    })

    const text = container.textContent ?? ''
    expect(text).toContain('selected-output')
    expect(text).not.toContain('Command output deferred while scrolling')
    expect(normalizedCommandBodyCalls).toHaveBeenCalled()
  })

  it('keeps completed Codex command toolbar metadata while scroll-critical', () => {
    normalizedCommandBodyCalls.mockClear()

    const { container } = renderCodexMessageBubble({
      type: 'commandExecution',
      command: 'printf metadata-output',
      aggregatedOutput: 'metadata-output\nline 2\nline 3\nline 4',
      exitCode: 0,
      status: 'completed',
    }, {
      syntaxHighlightingPaused: () => true,
    })

    expect(container.querySelector('[data-command-result-deferred]')).toBeNull()
    expect(container.textContent ?? '').toContain('metadata-output')
    expect(container.querySelector('[aria-label="Expand"]')).not.toBeNull()
    // ONE transform answers both halves. The toolbar's collapse check reads
    // `normalizedCommandBody`, the same function the body reads, so the two cannot
    // disagree on whether the output clips -- and neither normalizes it twice.
    expect(normalizedCommandBodyCalls).toHaveBeenCalled()
  })

  it('renders completed Codex ANSI command output with ANSI highlighting when unpaused', () => {
    renderAnsiCalls.mockClear()

    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'printf colored-output',
      aggregatedOutput: '\x1B[31mcolored-output\x1B[0m',
      exitCode: 0,
      status: 'completed',
    })

    expect(container.textContent ?? '').toContain('colored-output')
    expect(renderAnsiCalls).toHaveBeenCalled()
    expect(container.querySelector('pre.highlights')).not.toBeNull()
  })

  it('keeps completed Codex command output mounted during premeasure without ANSI rendering', () => {
    renderAnsiCalls.mockClear()
    normalizedCommandBodyCalls.mockClear()

    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'printf premeasure-output',
      aggregatedOutput: '\x1B[31mpremeasure-output\x1B[0m\nline 2',
      exitCode: 0,
      status: 'completed',
    }, {
      premeasureMode: true,
    })

    const text = container.textContent ?? ''
    expect(text).toContain('premeasure-output')
    expect(renderAnsiCalls).not.toHaveBeenCalled()
    expect(normalizedCommandBodyCalls).toHaveBeenCalled()
  })
})

describe('claude Bash interrupted renders "Interrupted"', () => {
  it('renders the Interrupted status when tool_use_result.interrupted is true', () => {
    const parsed = makeBashResult({
      tool_name: 'Bash',
      stdout: 'partial',
      interrupted: true,
    }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    expect(container.textContent ?? '').toContain('Interrupted')
  })
})

describe('claude Bash success hides the success status row', () => {
  it('renders stdout without a Success label', () => {
    const parsed = makeBashResult({
      tool_name: 'Bash',
      stdout: 'all good',
    }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    expect(container.textContent ?? '').toContain('all good')
    expect(container.textContent ?? '').not.toContain('Success')
  })
})

describe('command result with empty output shows a hint with duration/exit', () => {
  it('codex commandExecution: empty aggregatedOutput renders [no output] · duration · exit', () => {
    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'bun eslint src',
      aggregatedOutput: null,
      exitCode: 0,
      durationMs: 994,
      status: 'completed',
    })
    const text = container.textContent ?? ''
    expect(text).toContain('[no output]')
    expect(text).toContain('994ms')
    expect(text).toContain('exit 0')
  })

  it('codex commandExecution: empty output without duration omits the duration part', () => {
    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'true',
      aggregatedOutput: '',
      exitCode: 0,
      status: 'completed',
    })
    const text = container.textContent ?? ''
    expect(text).toContain('[no output]')
    expect(text).toContain('exit 0')
    expect(text).not.toContain('ms')
  })

  it('codex commandExecution: non-empty output does not render [no output]', () => {
    const { container } = renderCodexItem({
      type: 'commandExecution',
      command: 'echo hi',
      aggregatedOutput: 'hi',
      exitCode: 0,
      durationMs: 12,
      status: 'completed',
    })
    const text = container.textContent ?? ''
    expect(text).not.toContain('[no output]')
    expect(text).toContain('hi')
  })

  it('claude Bash: empty stdout renders [no output] hint', () => {
    const parsed = makeBashResult({
      tool_name: 'Bash',
      stdout: '',
    }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    expect(container.textContent ?? '').toContain('[no output]')
  })
})

describe('command result \\r progress normalization', () => {
  it('claude Bash: 4 \\r-separated progress segments render verbatim with no ellipsis', () => {
    // Default 3-row collapse would hide the tail; the threshold widening for
    // hadCarriageReturns must keep all 4 lines visible.
    const parsed = makeBashResult({
      tool_name: 'Bash',
      stdout: 'Rebasing (1/4)\rRebasing (2/4)\rRebasing (3/4)\rDone',
    }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    const text = container.textContent ?? ''
    expect(text).toContain('Rebasing (1/4)')
    expect(text).toContain('Rebasing (2/4)')
    expect(text).toContain('Rebasing (3/4)')
    expect(text).toContain('Done')
    expect(text).not.toContain('…')
  })

  it('claude Bash: 8 \\r-separated progress segments collapse to head 3 + … + tail 3', () => {
    const stdout = [
      's1',
      's2',
      's3',
      's4',
      's5',
      's6',
      's7',
      's8',
    ].join('\r')
    const parsed = makeBashResult({ tool_name: 'Bash', stdout }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'Bash' })
    const text = container.textContent ?? ''
    expect(text).toContain('s1')
    expect(text).toContain('s2')
    expect(text).toContain('s3')
    expect(text).toContain('…')
    expect(text).toContain('s6')
    expect(text).toContain('s7')
    expect(text).toContain('s8')
    expect(text).not.toContain('s4')
    expect(text).not.toContain('s5')
  })
})

// Regression for "no expand/collapse button on rebase output". The body
// normalizes \r-overwrites into separate lines (so a 3-raw-line stdout can
// render as 9 lines), but `meta.collapsible` was counting raw \n only — so
// the toolbar's expand button never appeared over output the body actually
// clipped. These tests pin the post-normalize line count into the meta so
// the toolbar and body agree.
describe('command result collapsibility accounts for \\r-normalized line count', () => {
  it('claude Bash: rebase progress (3 raw lines, 9 normalized lines) is reported as collapsible', () => {
    const stdout = 'From github.com:leapmux/leapmux\n * branch              main       -> FETCH_HEAD\nRebasing (1/6)\rRebasing (2/6)\rRebasing (3/6)\rRebasing (4/6)\rRebasing (5/6)\rRebasing (6/6)\rSuccessfully rebased and updated refs/heads/grid-layout.'
    const parsed = makeBashResult({ tool_name: 'Bash', stdout }, stdout)
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, parsed, { spanType: 'Bash' })
    expect(meta?.collapsible).toBe(true)
  })

  it('claude Bash: short \\r progress (no clip) is NOT reported as collapsible', () => {
    // 4 \r-segments → 4 normalized lines. Threshold widens to 7 because of
    // the \r, so 4 ≤ 7 means the body shows everything; meta should agree.
    const stdout = 'Rebasing (1/4)\rRebasing (2/4)\rRebasing (3/4)\rDone'
    const parsed = makeBashResult({ tool_name: 'Bash', stdout }, stdout)
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, parsed, { spanType: 'Bash' })
    expect(meta?.collapsible).toBe(false)
  })

  it('claude Bash: plain output preserves the standard 3-row collapse threshold', () => {
    const stdout = 'a\nb\nc\nd'
    const parsed = makeBashResult({ tool_name: 'Bash', stdout }, stdout)
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, parsed, { spanType: 'Bash' })
    expect(meta?.collapsible).toBe(true)
  })

  it('claude Bash: plain output at the threshold (3 lines, no \\r) is NOT collapsible', () => {
    const stdout = 'a\nb\nc'
    const parsed = makeBashResult({ tool_name: 'Bash', stdout }, stdout)
    const meta = providerToolMeta(AgentProvider.CLAUDE_CODE, parsed, { spanType: 'Bash' })
    expect(meta?.collapsible).toBe(false)
  })

  it('codex commandExecution: rebase-style \\r progress is reported as collapsible', () => {
    const aggregatedOutput = 'From origin\n * branch    main       -> FETCH_HEAD\nRebasing (1/6)\rRebasing (2/6)\rRebasing (3/6)\rRebasing (4/6)\rRebasing (5/6)\rRebasing (6/6)\rDone.'
    const meta = providerToolMeta(AgentProvider.CODEX, {
      item: {
        type: 'commandExecution',
        status: 'completed',
        aggregatedOutput,
        exitCode: 0,
      },
    }, { spanType: 'commandExecution' })
    expect(meta?.collapsible).toBe(true)
  })
})

describe('retained command completion', () => {
  const output = 'partial command output'
  const command = 'printf partial'
  // `spanType` is the worker's record of the tool name. Copilot's completion event
  // carries no name of its own, so that record is what identifies the command.
  const cases: Array<{ provider: AgentProvider, result: Record<string, unknown>, spanType?: string }> = [
    {
      provider: AgentProvider.CODEX,
      result: {
        item: {
          id: 'call',
          type: 'commandExecution',
          status: 'inProgress',
          command,
          aggregatedOutput: output,
        },
      },
    },
    {
      provider: AgentProvider.PI,
      result: {
        type: 'tool_execution_end',
        toolCallId: 'call',
        toolName: 'bash',
        args: { command },
        result: {
          content: [
            { type: 'text', text: output },
          ],
        },
        isError: true,
      },
    },
    {
      provider: AgentProvider.ZCODE,
      result: {
        type: 'tool.updated',
        payload: {
          kind: 'result',
          toolCallId: 'call',
          toolName: 'Bash',
          input: { command },
          result: { success: false, content: output },
        },
      },
    },
    // omp's retained row is the call's own START frame, with the partial result the
    // worker kept beside it already merged in.
    {
      provider: AgentProvider.OH_MY_PI,
      result: {
        type: 'tool_execution_start',
        toolCallId: 'call',
        toolName: 'bash',
        args: { command },
        result: {
          content: [
            { type: 'text', text: output },
          ],
          details: {},
        },
      },
    },
    // Copilot's interrupted command is its own completion event. The turn's
    // interruption reaches the row as the message completion, not as a status word.
    {
      provider: AgentProvider.GITHUB_COPILOT,
      result: copilotToolComplete('call', {
        success: false,
        result: { content: output },
      }),
      spanType: 'bash',
    },
    // The Worker closes the running native item with the output observed before interruption.
    {
      provider: AgentProvider.KIMI_CODE,
      result: kimiConversationToolRecord('result', {
        item_id: 'call',
        name: 'Bash',
        input: { command },
        output,
      }),
      spanType: 'Bash',
    },
    // MiMo's cut command is its last running update, which states the output so far.
    {
      provider: AgentProvider.MIMO_CODE,
      result: toolFrame(MIMO_TOOL.Bash, {
        status: MIMO_TOOL_STATUS.Running,
        input: { command },
        metadata: { output },
      }, 'call'),
      spanType: MIMO_TOOL.Bash,
    },
    {
      provider: AgentProvider.OPENCODE,
      result: openCodeToolPart('call', 'shell', { command }, {
        status: 'running',
        metadata: { output },
      }),
      spanType: 'shell',
    },
    ...[
      AgentProvider.KILO,
      AgentProvider.GOOSE,
      AgentProvider.REASONIX,
      AgentProvider.CURSOR,
      AgentProvider.GROK_BUILD,
      AgentProvider.KIRO,
      AgentProvider.QWEN_CODE,
    ].map(provider => ({
      provider,
      result: {
        sessionUpdate: 'tool_call_update',
        toolCallId: 'call',
        title: 'Run command',
        kind: 'execute',
        status: 'in_progress',
        rawInput: { command },
        content: [
          {
            type: 'content',
            content: { type: 'text', text: output },
          },
        ],
      },
    })),
  ]
  it.each(cases)('uses the shared interrupted result for provider $provider', ({ provider, result, spanType }) => {
    const parsed = {
      ...input(result, null, provider),
      completion: MessageCompletion.INTERRUPTED,
    }
    const plugin = providerFor(provider)!
    expect(['tool_use', 'tool_result']).toContain(plugin?.transcript.classify(parsed).kind)
    expect(plugin?.transcript.spanRole?.(parsed)).toBe('result')
    const { container } = render(() => renderMessageContent(result, {
      premeasureMode: true,
      spanId: 'call',
      spanType,
      sources: testMessageSources({
        current: () => parsed,
      }),
    }, plugin?.transcript.classify(parsed), provider, MessageCompletion.INTERRUPTED))
    expect(container.textContent).toContain(output)
    expect(container.textContent).toContain('Interrupted')
    expect(container.textContent).not.toContain('Success')
    expect(container.textContent).not.toContain('Text truncated')
    expect(container.textContent?.match(/Interrupted/g)).toHaveLength(1)
  })
})

// One state, one word. A failed tool row reaches the reader through two routes --
// the provider's own error flag, and LeapMux's completion column -- and the two said
// "Error" and "Failed" for the same outcome. A live failure census read both in one
// sitting: Claude Code's web fetch showed `Error` and OpenCode's showed `Failed`
// (RL-017). The interrupted state was unified already; this is the other half.
describe('canonical failure word across the two routes', () => {
  const output = 'partial output before the failure'
  const command = 'false'
  const cases: Array<{ provider: AgentProvider, result: Record<string, unknown>, spanType?: string }> = [
    {
      provider: AgentProvider.CLAUDE_CODE,
      result: makeBashResult({ tool_name: 'Bash', stdout: output, stderr: '' }, output, true),
      spanType: 'Bash',
    },
    {
      provider: AgentProvider.GITHUB_COPILOT,
      result: copilotToolComplete('call', {
        success: false,
        result: { content: output },
      }),
      spanType: 'bash',
    },
    {
      provider: AgentProvider.KIMI_CODE,
      result: kimiConversationToolRecord('result', {
        item_id: 'call',
        name: 'Bash',
        input: { command },
        status: 'ended',
        outcome: 'failed',
        error: `${output}\nCommand failed with exit code: 1.`,
      }),
      spanType: 'Bash',
    },
    // A MiMo turn that fails while a command runs ends the command with its last
    // running update, and the completion column states the failure.
    {
      provider: AgentProvider.MIMO_CODE,
      result: toolFrame(MIMO_TOOL.Bash, {
        status: MIMO_TOOL_STATUS.Running,
        input: { command },
        metadata: { output },
      }, 'call'),
      spanType: MIMO_TOOL.Bash,
    },
    {
      provider: AgentProvider.OPENCODE,
      result: openCodeToolPart('call', 'shell', { command }, {
        status: 'error',
        content: [
          { type: 'text', text: output },
        ],
        error: { type: 'tool.execution', message: 'Command failed' },
      }),
      spanType: 'shell',
    },
    ...[
      AgentProvider.KILO,
      AgentProvider.GOOSE,
      AgentProvider.REASONIX,
      AgentProvider.CURSOR,
    ].map(provider => ({
      provider,
      result: {
        sessionUpdate: 'tool_call_update',
        toolCallId: 'call',
        title: 'Run command',
        kind: 'execute',
        status: 'failed',
        rawInput: { command },
        content: [
          {
            type: 'content',
            content: { type: 'text', text: output },
          },
        ],
      },
    })),
  ]
  it.each(cases)('uses the shared failure word for provider $provider', ({ provider, result, spanType }) => {
    const parsed = {
      ...input(result, null, provider),
      completion: MessageCompletion.ERROR,
    }
    const plugin = providerFor(provider)!
    const { container } = render(() => renderMessageContent(result, {
      premeasureMode: true,
      spanId: 'call',
      spanType,
      sources: testMessageSources({
        current: () => parsed,
      }),
    }, plugin?.transcript.classify(parsed), provider, MessageCompletion.ERROR))
    expect(container.textContent).toContain('Error')
    expect(container.textContent).not.toContain('Failed')
    expect(container.textContent).not.toContain('Success')
  })
})

// The Worker stores a tool result that its frame marks as failed with an error
// completion (Qoder CLI `is_error`, Codewhale `item.failed`). The row already
// states that failure, and states it more exactly: the code of the command. The
// generic header of the completion must not replace it.
describe('a failed command under an error completion', () => {
  // Verbatim shape of a Qoder CLI 0.2.x Bash result for `printf ... >&2; exit 7`.
  const qoderFailedBash = {
    type: 'user',
    message: {
      role: 'user',
      content: [
        {
          type: 'tool_result',
          tool_use_id: 'shell-call',
          content: 'Exit code 7\nSHELLERR77',
          is_error: true,
        },
      ],
    },
    session_id: 'qoder-session',
    tool_use_result: {
      kind: 'completed',
      stdout: 'SHELLERR77',
      stderr: '',
      exitCode: 7,
      signal: null,
      interrupted: false,
      isError: true,
    },
  }

  function renderFailedRow(completion: MessageCompletion) {
    const parsed = {
      ...input(qoderFailedBash, null, AgentProvider.QODER),
      completion,
    }
    const plugin = providerFor(AgentProvider.QODER)!
    return render(() => renderMessageContent(qoderFailedBash, {
      premeasureMode: true,
      spanType: 'Bash',
      sources: testMessageSources({
        current: () => parsed,
      }),
    }, plugin.transcript.classify(parsed), AgentProvider.QODER, completion))
  }

  it('keeps the exit code of the row in its one failure header', () => {
    const { container } = renderFailedRow(MessageCompletion.ERROR)
    expect(container.textContent).toContain('Error (exit 7)')
    expect(container.textContent?.match(/Error/g)).toHaveLength(1)
  })

  it('draws the same header as the row without the completion', () => {
    const withCompletion = renderFailedRow(MessageCompletion.ERROR).container.textContent
    const withoutCompletion = renderFailedRow(MessageCompletion.UNSPECIFIED).container.textContent
    expect(withCompletion).toBe(withoutCompletion)
  })
})

describe('command output preservation', () => {
  it('keeps HTML and CSS text that a command prints', () => {
    const output = '<div class="toolUseHeader__test">Printed HTML</div>\nAfter HTML'
    const { container } = renderCodexItem({
      type: 'commandExecution',
      id: 'html',
      command: 'cat fixture.html',
      aggregatedOutput: output,
      status: 'completed',
      exitCode: 0,
    }, { premeasureMode: true })
    expect(container.textContent).toContain(output)
    expect(container.querySelector('div.toolUseHeader__test')).toBeNull()
  })
})

describe('retained file completion', () => {
  it.each([
    {
      provider: AgentProvider.PI,
      result: {
        type: 'tool_execution_end',
        toolCallId: 'read',
        toolName: 'read',
        isError: true,
        result: {
          content: [
            { type: 'text', text: 'partial file output' },
          ],
        },
      },
    },
    {
      provider: AgentProvider.ZCODE,
      result: {
        type: 'tool.updated',
        payload: {
          kind: 'result',
          toolCallId: 'read',
          toolName: 'Read',
          result: { success: false, content: 'partial file output' },
        },
      },
    },
    {
      provider: AgentProvider.KIMI_CODE,
      result: kimiConversationToolRecord('result', {
        item_id: 'read',
        name: 'Read',
        input: { path: '/a.ts' },
        output: 'partial file output',
      }),
    },
    {
      provider: AgentProvider.OH_MY_PI,
      result: {
        type: 'tool_execution_start',
        toolCallId: 'read',
        toolName: 'read',
        args: { path: '/p/a.ts' },
        result: {
          content: [
            { type: 'text', text: 'partial file output' },
          ],
          details: {},
        },
      },
    },
  ])('renders one interruption header for a file result from provider $provider', ({ provider, result }) => {
    const parsed = {
      ...input(result, null, provider),
      completion: MessageCompletion.INTERRUPTED,
    }
    const plugin = providerFor(provider)!
    const { container } = render(() => renderMessageContent(result, {
      premeasureMode: true,
      sources: testMessageSources({
        current: () => parsed,
      }),
    }, plugin?.transcript.classify(parsed), provider, MessageCompletion.INTERRUPTED))
    expect(container.textContent?.match(/Interrupted/g)).toHaveLength(1)
    expect(container.textContent).not.toMatch(/Failed|Error|Text truncated/)
    expect(container.textContent).toContain('partial file output')
  })
})
