import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { MessageUiKey } from '~/components/chat/messageUiKeys'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, For } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerFile } from '~/api/workerRpc'
import { codeCopyHostClass } from '~/components/chat/markdownEditor/markdownContent.css'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { MessageBubble } from '~/components/chat/MessageBubble'
import { classifyAgentMessage } from '~/components/chat/messageClassifier'
import { MessageContextMenuHostProvider } from '~/components/chat/MessageContextMenuHost'
import { messageRowChromeClass } from '~/components/chat/messageRowLayout'
import * as chatStyles from '~/components/chat/messageStyles.css'
import { MESSAGE_UI_KEY } from '~/components/chat/messageUiKeys'
import { createRenderReadinessScope, READINESS_REQUEST_LIMIT_MS } from '~/components/chat/renderReadiness'
import { OPTION_ID_PERMISSION_MODE } from '~/components/chat/settingsGroups'
import { toolBodyContent, toolHeaderTimestamp, toolUseHeader } from '~/components/chat/toolStyles.css'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import { COPILOT_MODE, COPILOT_OPTION, COPILOT_PERMISSION_MODE } from '~/generated/contracts/copilot-protocol'
import { MESSAGE_METADATA_FIELD, MESSAGE_SUPPLEMENT_FIELD, TOOL_OUTCOME } from '~/generated/contracts/worker-vocab'
import { ZCODE_TOOL } from '~/generated/contracts/zcode-protocol'
import { ControlDecisionSchema, ControlPromptSchema } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentProvider, AvailableOptionGroupSchema, ContentCompression, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { KEY_BROWSER_PREFS, localStorageSet } from '~/lib/browserStorage'
import { _resetLocalMarkdownImageCacheForTest } from '~/lib/localMarkdownImages'
import { clearSettingsLabelCache, updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { deferred } from '~/test-support/async'
import { classSelector } from '~/test-support/composedClass'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { testMessageContext } from '~/test-support/messageContext'
import { makeControlResponseMessage, makeMessage, rawContent, wrapContent } from '~/test-support/messageFactory'
import { pngBase64 } from '~/test-support/pngFixture'
import { expectReleasedAtRequestLimit } from '~/test-support/renderReadiness'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import { createTranscriptScenario } from '~/test-support/transcriptScenario'

// The jsdom Worker fixture renders Markdown. Wait for its replies before reading it.

// Track clipboard writes for assertions.
let clipboardContent: string | null = null

beforeEach(() => {
  clipboardContent = null
  Object.assign(navigator, {
    clipboard: {
      writeText: vi.fn((text: string) => {
        clipboardContent = text
        return Promise.resolve()
      }),
    },
  })
})

function makeMsg(overrides: Partial<Parameters<typeof makeMessage>[0]>) {
  return makeMessage({ createdAt: '2025-01-15T10:00:00.000Z', ...overrides })
}

describe('MessageBubble category', () => {
  it('marks the bubble with its category', () => {
    const message = makeMsg({
      source: MessageSource.USER,
      content: rawContent({ content: 'Hello' }),
    })
    const view = render(() => <PreferencesProvider><MessageBubble message={message} /></PreferencesProvider>)
    expect(view.getByTestId('message-bubble')).toHaveAttribute('data-category', 'user_content')
  })
})

// The whole path of a message from another agent: the Worker's stored row with
// the sender in its metadata, the shared extraction, and the line that states
// the sender by the title that the host resolves.
describe('MessageBubble a message from another agent', () => {
  const fromAgent = (provider: AgentProvider) => makeMsg({
    source: MessageSource.USER,
    agentProvider: provider,
    content: rawContent({ content: 'Run the tests' }),
    supplementalContent: rawContent({
      metadata: {
        [MESSAGE_METADATA_FIELD.AgentMessageSender]: { tabId: 'sender-tab', provider: 'AGENT_PROVIDER_CLAUDE_CODE' },
      },
    }),
  })

  it.each([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX, AgentProvider.OPENCODE])('states the sender by the title that the host resolves, in a transcript of provider %s', async (provider) => {
    const tabTitle = vi.fn((tabId: string) => (tabId === 'sender-tab'
      ? 'Fix flaky spec'
      : undefined))
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={fromAgent(provider)} host={{ tabTitle }} />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()
    expect(screen.getByTestId('agent-message-sender')).toHaveTextContent('Message from Fix flaky spec (Claude Code)')
    expect(screen.getByTestId('message-content')).toHaveTextContent('Run the tests')
    expect(screen.getByTestId('message-bubble')).toHaveAttribute('data-role', 'user')
    expect(tabTitle).toHaveBeenCalledWith('sender-tab')
  })

  it('states no sender on the user\'s own message', () => {
    render(() => (
      <PreferencesProvider>
        <MessageBubble
          message={makeMsg({
            source: MessageSource.USER,
            content: rawContent({ content: 'Run the tests' }),
          })}
          host={{
            tabTitle: () => 'Fix flaky spec',
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.queryByTestId('agent-message-sender')).toBeNull()
  })
})

function testSelectionDestination(onInsert?: (text: string) => void) {
  return {
    title: '',
    insert: (text: string) => {
      onInsert?.(text)
      return true
    },
    formatSourcePath: (path: string) => path,
  }
}

describe('standalone MCP result actions', () => {
  const output = Array.from({ length: 8 }, (_, index) => `Line ${index}`).join('\n')
  it.each([
    {
      provider: AgentProvider.ZCODE,
      content: {
        type: 'tool.updated',
        payload: {
          kind: 'result',
          toolCallId: 'call',
          result: {
            success: true,
            content: output,
            display: { kind: 'mcp_tool', serverName: 'docs', toolName: 'lookup' },
          },
        },
      },
    },
    {
      provider: AgentProvider.CODEX,
      content: {
        item: {
          id: 'call',
          type: 'mcpToolCall',
          status: 'completed',
          server: 'docs',
          tool: 'lookup',
          arguments: {},
          result: {
            content: [
              { type: 'text', text: output },
            ],
          },
        },
      },
    },
    {
      provider: AgentProvider.PI,
      content: {
        type: 'tool_execution_end',
        toolCallId: 'call',
        toolName: 'mcp',
        result: {
          content: [
            { type: 'text', text: output },
          ],
          details: { server: 'docs', tool: 'lookup' },
        },
      },
    },
  ])('renders one result toolbar for provider $provider', ({ provider, content }) => {
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={makeMsg({
          agentProvider: provider,
          source: MessageSource.AGENT,
          spanId: 'call',
          content: rawContent(content),
        })}
        />
      </PreferencesProvider>
    ))
    expect(screen.getAllByTestId('message-toolbar')).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Expand', hidden: true })).toHaveLength(1)
    expect(screen.getAllByTestId('message-copy-json')).toHaveLength(1)
  })
})

// A result row draws its actions in the outer toolbar, which reads the meta of the row.
// A header that clips words is no fact of the meta: the row reports it, and the toolbar
// offers Expand for it as the row's own toolbar does.
describe('outer toolbar of a tool row whose header clips', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  /** A finished Codex MCP call with a short result: nothing in its meta to expand. */
  const shortResult = () => makeMsg({
    agentProvider: AgentProvider.CODEX,
    source: MessageSource.AGENT,
    spanId: 'clipped-header',
    content: rawContent({
      item: {
        id: 'clipped-header',
        type: 'mcpToolCall',
        status: 'completed',
        server: 'docs',
        tool: 'lookup',
        arguments: {},
        result: {
          content: [
            { type: 'text', text: 'one line' },
          ],
        },
      },
    }),
  })

  it('offers no Expand while the header fits', () => {
    render(() => <PreferencesProvider><MessageBubble message={shortResult()} /></PreferencesProvider>)
    expect(screen.queryByRole('button', { name: /^Expand(?:\s|$)/u, hidden: true })).toBeNull()
  })

  it('offers Expand when the header clips', () => {
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockReturnValue(240)
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(100)
    render(() => <PreferencesProvider><MessageBubble message={shortResult()} /></PreferencesProvider>)
    expect(screen.getAllByTestId('message-toolbar')).toHaveLength(1)
    expect(screen.getByRole('button', { name: /^Expand(?:\s|$)/u, hidden: true })).toBeInTheDocument()
  })

  // A row whose outcome note replaces its body draws no tool row, so nothing on it reads
  // its expand state. An Expand there would toggle a state that nothing draws.
  it('offers no Expand on a result row whose outcome note replaces its body', () => {
    const message = makeMsg({
      agentProvider: AgentProvider.ZCODE,
      source: MessageSource.AGENT,
      spanId: 'call',
      spanType: ZCODE_TOOL.Bash,
      content: rawContent({
        type: 'tool.updated',
        payload: {
          kind: 'scheduled',
          toolCallId: 'call',
          toolName: ZCODE_TOOL.Bash,
          input: {
            command: Array.from({ length: 30 }, (_, i) => `make step-${i}`).join('\n'),
          },
        },
      }),
      supplementalContent: rawContent({
        [MESSAGE_SUPPLEMENT_FIELD.Metadata]: {
          [MESSAGE_METADATA_FIELD.ToolOutcome]: {
            [TOOL_OUTCOME.FieldSource]: TOOL_OUTCOME.SourceBatchSummary,
            [TOOL_OUTCOME.FieldOutcome]: TOOL_OUTCOME.OutcomeSucceeded,
          },
        },
      }),
    })
    render(() => <PreferencesProvider><MessageBubble message={message} /></PreferencesProvider>)
    expect(screen.getByRole('note')).toHaveTextContent('The agent sent no result for this call')
    expect(screen.queryByRole('button', { name: 'Show full command', hidden: true })).toBeNull()
  })

  // The outcome note can arrive in place after the row drew its tool row. The tool row
  // that reported Expand is then gone, so its report must go with it.
  it('withdraws the Expand of a tool row that an outcome note replaces in place', () => {
    const scheduled = {
      agentProvider: AgentProvider.ZCODE,
      source: MessageSource.AGENT,
      spanId: 'call',
      spanType: ZCODE_TOOL.Bash,
      content: rawContent({
        type: 'tool.updated',
        payload: {
          kind: 'scheduled',
          toolCallId: 'call',
          toolName: ZCODE_TOOL.Bash,
          input: {
            command: Array.from({ length: 30 }, (_, i) => `make step-${i}`).join('\n'),
          },
        },
      }),
    }
    const [message, setMessage] = createSignal(makeMsg(scheduled))
    render(() => <PreferencesProvider><MessageBubble message={message()} /></PreferencesProvider>)
    expect(screen.getAllByRole('button', { name: 'Show full command', hidden: true }).length).toBeGreaterThan(0)

    setMessage(makeMsg({
      ...scheduled,
      supplementalRevision: 1n,
      supplementalContent: rawContent({
        [MESSAGE_SUPPLEMENT_FIELD.Metadata]: {
          [MESSAGE_METADATA_FIELD.ToolOutcome]: {
            [TOOL_OUTCOME.FieldSource]: TOOL_OUTCOME.SourceBatchSummary,
            [TOOL_OUTCOME.FieldOutcome]: TOOL_OUTCOME.OutcomeSucceeded,
          },
        },
      }),
    }))
    expect(screen.getByRole('note')).toHaveTextContent('The agent sent no result for this call')
    expect(screen.queryByRole('button', { name: 'Show full command', hidden: true })).toBeNull()
  })
})

describe('tool call bubble identity', () => {
  it('keeps one call ID on its request and result without marking a text row', () => {
    const request = makeMsg({
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      seq: 1n,
      spanId: 'toolu_image',
      spanType: 'Read',
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            {
              type: 'tool_use',
              id: 'toolu_image',
              name: 'Read',
              input: { file_path: 'image.png' },
            },
          ],
        },
      }),
    })
    const result = makeMsg({
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      seq: 2n,
      spanId: 'toolu_image',
      spanType: 'Read',
      content: rawContent({
        type: 'user',
        message: {
          content: [
            { type: 'tool_result', tool_use_id: 'toolu_image', content: 'Image opened.' },
          ],
        },
      }),
    })
    const text = makeMsg({
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      seq: 3n,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'Done.' },
          ],
        },
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={request} />
        <MessageBubble message={result} />
        <MessageBubble message={text} />
      </PreferencesProvider>
    ))

    const bubbles = screen.getAllByTestId('message-bubble')
    expect(bubbles[0]).toHaveAttribute('data-tool-call-id', 'toolu_image')
    expect(bubbles[0]).toHaveAttribute('data-tool-row-role', 'request')
    expect(bubbles[0]).toHaveAttribute('data-tool-status')
    expect(bubbles[0]).toHaveAttribute('data-message-seq', '1')
    expect(bubbles[1]).toHaveAttribute('data-tool-call-id', 'toolu_image')
    expect(bubbles[1]).toHaveAttribute('data-tool-row-role', 'result')
    expect(bubbles[1]).toHaveAttribute('data-tool-status', 'completed')
    expect(bubbles[1]).toHaveAttribute('data-message-seq', '2')
    expect(bubbles[2]).not.toHaveAttribute('data-tool-call-id')
    expect(bubbles[2]).not.toHaveAttribute('data-tool-status')
    expect(bubbles[2]).not.toHaveAttribute('data-message-seq')
  })
})

/** Click the "Copy Raw JSON" button and return the parsed clipboard content. */
async function copyRawJson(): Promise<Record<string, unknown>> {
  const btn = screen.getByTestId('message-copy-json')
  fireEvent.click(btn)
  await waitFor(() => expect(clipboardContent).not.toBeNull())
  return JSON.parse(clipboardContent!)
}

interface ControlledCopyCallbacks {
  /**
   * Run the pending idle callbacks, each with a deadline whose `timeRemaining`
   * is `timeRemaining` (50 ms by default). Returns how many ran.
   */
  runIdle: (timeRemaining?: () => number) => number
  deliverMutations: (target: Node) => number
}

/** Run real mutation handlers and idle callbacks when the test explicitly requests them. */
async function withControlledCopyCallbacks(run: (callbacks: ControlledCopyCallbacks) => Promise<void>): Promise<void> {
  const idleCallbacks = new Map<number, IdleRequestCallback>()
  let nextIdleId = 0
  vi.stubGlobal('requestIdleCallback', (callback: IdleRequestCallback) => {
    const id = ++nextIdleId
    idleCallbacks.set(id, callback)
    return id
  })
  vi.stubGlobal('cancelIdleCallback', (id: number) => idleCallbacks.delete(id))
  const NativeMutationObserver = globalThis.MutationObserver
  const observers: ControlledMutationObserver[] = []
  class ControlledMutationObserver extends NativeMutationObserver {
    readonly targets = new Set<Node>()
    readonly records: MutationRecord[]
    readonly callback: MutationCallback

    constructor(callback: MutationCallback) {
      const records: MutationRecord[] = []
      super(batch => records.push(...batch))
      this.records = records
      this.callback = callback
      observers.push(this)
    }

    override observe(target: Node, options?: MutationObserverInit): void {
      this.targets.add(target)
      super.observe(target, options)
    }
  }
  vi.stubGlobal('MutationObserver', ControlledMutationObserver)
  try {
    await run({
      runIdle: (timeRemaining = () => 50) => {
        const pending = [
          ...idleCallbacks.values(),
        ]
        idleCallbacks.clear()
        for (const callback of pending) {
          callback({
            didTimeout: false,
            timeRemaining,
          })
        }
        return pending.length
      },
      deliverMutations: (target) => {
        let delivered = 0
        for (const observer of observers) {
          if (!observer.targets.has(target))
            continue
          const records = [
            ...observer.records.splice(0),
            ...observer.takeRecords(),
          ]
          if (records.length === 0)
            continue
          delivered += records.length
          observer.callback(records, observer)
        }
        return delivered
      },
    })
  }
  finally {
    cleanup()
    vi.unstubAllGlobals()
  }
}

// ---------------------------------------------------------------------------
// Helper: build AskUserQuestion thread messages
// ---------------------------------------------------------------------------

function askUserQuestionToolUse(questions: Array<{ header: string }>) {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_ask_1',
          name: 'AskUserQuestion',
          input: {
            questions: questions.map(q => ({
              question: `Question about ${q.header}?`,
              header: q.header,
              multiSelect: false,
              options: [
                { label: 'Option A', description: 'First option' },
                { label: 'Option B', description: 'Second option' },
              ],
            })),
          },
        },
      ],
    },
  }
}

// ---------------------------------------------------------------------------
// AskUserQuestion thread rendering
// ---------------------------------------------------------------------------

describe('askUserQuestion thread rendering', () => {
  it('shows question text for single-question tool_use', async () => {
    const parent = askUserQuestionToolUse([
      { header: 'Uncommitted' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Question about Uncommitted?')
    expect(bubble).toHaveTextContent('Option A')
    expect(bubble).toHaveTextContent('Option B')
  })

  it('shows question count for multi-question tool_use', async () => {
    const parent = askUserQuestionToolUse([
      { header: 'Auth' },
      { header: 'Database' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()

    const bubble = screen.getByTestId('message-content')
    // The row starts with the first question's header. The body includes both questions.
    expect(bubble).toHaveTextContent('Auth')
    expect(bubble).toHaveTextContent('Question about Auth?')
    expect(bubble).toHaveTextContent('Database')
  })
})

// ---------------------------------------------------------------------------
// result_divider dispatch
// ---------------------------------------------------------------------------

describe('result_divider dispatch', () => {
  it('renders a turn-end divider for a registered provider result', () => {
    // Happy path: a CLAUDE_CODE result classifies as result_divider and renders
    // through the shared row extraction as the turn-end row.
    const msg = makeMsg({
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.CLAUDE_CODE,
      content: rawContent({
        type: 'result',
        is_error: false,
        subtype: 'success',
        result: 'done',
        duration_ms: 1095,
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Turn ended (1.1s)')
    expect(bubble).not.toHaveTextContent('duration_ms')
  })

  it('marks a result-divider error <pre> (non-markdown) so its copy button positions top-right', async () => {
    // The result error uses a pre element outside markdownContent. The code-copy-host class
    // positions its injected Copy button at the top right.

    const msg = makeMsg({
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.CLAUDE_CODE,
      completion: MessageCompletion.ERROR,
      content: rawContent({
        type: 'result',
        is_error: true,
        subtype: 'error_during_execution',
        result: '[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use',
        duration_ms: 261000,
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const content = screen.getByTestId('message-content')
    expect(content).toHaveTextContent('Error during execution')
    const pre = content.querySelector('pre')
    expect(pre).toBeInTheDocument()
    expect(pre).toHaveTextContent('ede_diagnostic')

    await waitFor(() => {
      expect(pre!.querySelector('.copy-code-button')).toBeInTheDocument()
      expect(pre!.classList.contains(codeCopyHostClass)).toBe(true)
    })
  })
})

// ---------------------------------------------------------------------------
// Unsupported provider display
// ---------------------------------------------------------------------------

describe('unsupported_provider rendering', () => {
  it('surfaces a loud error (not a guessed Claude render) for an UNSPECIFIED-provider message', () => {
    // An unknown provider displays the unsupported-provider error and Raw JSON. A result-shaped
    // payload must not become a Claude turn divider.

    const msg = makeMsg({
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.UNSPECIFIED,
      content: rawContent({
        type: 'result',
        is_error: false,
        subtype: 'success',
        result: 'done',
        duration_ms: 1095,
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    // agentProviderLabel supplies Unknown for the zero provider enum. The banner includes that
    // label and the numeric value.

    expect(bubble).toHaveTextContent('it does not know the agent: Unknown (0)')
    expect(bubble).not.toHaveTextContent('Turn ended (1.1s)')
    const banner = bubble.firstElementChild as HTMLElement
    expect(banner.style.color).toBe('var(--danger-text)')
  })

  it('labels an UNSPECIFIED-source message as "unknown" rather than masquerading as agent', () => {
    // An UNSPECIFIED source indicates a persistence defect.
    // sourceLabel must display an anomalous data-role instead of reporting it as agent.
    const msg = makeMsg({
      source: MessageSource.UNSPECIFIED,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'hi' },
          ],
        },
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    expect(screen.getByTestId('message-bubble')).toHaveAttribute('data-role', 'unknown')
  })
})

// ---------------------------------------------------------------------------
// rawJson (Copy Raw JSON feature)
// ---------------------------------------------------------------------------

describe('raw message bytes', () => {
  it('copies invalid original and supplemental bytes without replacement characters', async () => {
    const message = makeMsg({
      source: MessageSource.AGENT,
      content: new Uint8Array([0xFF, 0xFE]),
      supplementalContent: new Uint8Array([0xFE, 0xFF]),
    })
    render(() => <PreferencesProvider><MessageBubble message={message} /></PreferencesProvider>)
    const copied = await copyRawJson()
    expect(copied.content).toEqual({ compression: ContentCompression.NONE, base64: '//4=' })
    expect(copied.supplemental_content).toEqual({ compression: ContentCompression.NONE, base64: '/v8=' })
    expect(copied.content_decode_failed).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// Thinking message toolbar buttons (Quote / Copy Markdown)
// ---------------------------------------------------------------------------

describe('thinking message toolbar buttons', () => {
  it('shows Quote and Copy Markdown buttons for thinking messages', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: 'Let me think about this...' },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))

    expect(screen.queryByTestId('message-quote')).toBeInTheDocument()
    expect(screen.queryByTestId('message-copy-markdown')).toBeInTheDocument()
  })

  it('orders the toolbar timestamp, Copy Raw JSON, Copy Markdown, Paste, and Quote', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: 'Order matters.' },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))

    // Agent rows and tool rows share one left-to-right action order.

    const toolbar = screen.getByTestId('message-toolbar')
    const ids = [
      ...toolbar.querySelectorAll('[data-testid]'),
    ].map(el => el.getAttribute('data-testid'))
    expect(ids).toEqual([
      'message-copy-json',
      'message-copy-markdown',
      'message-paste',
      'message-quote',
    ])
    // The timestamp leads, ahead of every button.
    const timestamp = toolbar.querySelector(`.${toolHeaderTimestamp}`)
    expect(timestamp).not.toBeNull()
    expect(timestamp!.compareDocumentPosition(screen.getByTestId('message-copy-json')))
      .toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('keeps the mirrored order on a user row: Quote first, then the timestamp', () => {
    // A user row reverses its toolbar order. Quote stays closest to its bubble. Preserve that
    // order independently of the agent row.

    const msg = makeMsg({
      source: MessageSource.USER,
      content: rawContent({ content: 'ping' }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))

    const toolbar = screen.getByTestId('message-toolbar')
    const ids = [
      ...toolbar.querySelectorAll('[data-testid]'),
    ].map(el => el.getAttribute('data-testid'))
    expect(ids).toEqual([
      'message-quote',
      'message-copy-json',
      'message-paste',
      'message-copy-markdown',
    ])
    const timestamp = toolbar.querySelector(`.${toolHeaderTimestamp}`)
    expect(timestamp).not.toBeNull()
    expect(timestamp!.compareDocumentPosition(screen.getByTestId('message-quote')))
      .toBe(Node.DOCUMENT_POSITION_PRECEDING)
  })

  it('gives a message and a thought the same chrome-less band content class', () => {
    const bandContent = (inner: unknown) => {
      const { unmount } = render(() => (
        <PreferencesProvider>
          <MessageBubble message={makeMsg({
            source: MessageSource.AGENT,
            content: rawContent(inner),
          })}
          />
        </PreferencesProvider>
      ))
      const cls = screen.getByTestId('message-bubble').className
      unmount()
      return cls
    }

    // The row owns the band's background and borders. Its content element carries no bubble
    // decoration.

    const thought = bandContent({
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: 'hmm' },
        ],
      },
    })
    const text = bandContent({
      type: 'assistant',
      message: {
        content: [
          { type: 'text', text: 'hello' },
        ],
      },
    })
    expect(text).toContain(chatStyles.bandMessage)
    expect(thought).toBe(text)
    expect(text).not.toContain(chatStyles.messageBubble)
  })

  it('keeps inert Quote and Copy Markdown button slots during premeasure', async () => {
    const onReply = vi.fn()
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: 'Premeasure should keep toolbar geometry.' },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination(onReply)} premeasureMode />
      </PreferencesProvider>
    ))

    const quote = screen.getByTestId('message-quote')
    const copy = screen.getByTestId('message-copy-markdown')
    expect(quote).toBeInTheDocument()
    expect(copy).toBeInTheDocument()

    fireEvent.click(quote)
    fireEvent.click(copy)
    await Promise.resolve()

    expect(onReply).not.toHaveBeenCalled()
    expect(clipboardContent).toBeNull()
  })

  it('copies thinking content to clipboard via Copy Markdown', async () => {
    const thinkingText = 'Let me think step by step about this problem.'
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: thinkingText },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))

    const copyBtn = screen.getByTestId('message-copy-markdown')
    fireEvent.click(copyBtn)
    await waitFor(() => expect(clipboardContent).not.toBeNull())
    expect(clipboardContent).toBe(thinkingText)
  })
})

describe('premeasure tool action geometry', () => {
  it('keeps an inert in-flow tool-use raw JSON action slot during premeasure', async () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(askUserQuestionToolUse([
        { header: 'Premeasure' },
      ])),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} premeasureMode />
      </PreferencesProvider>
    ))

    const copyJson = screen.getByTestId('message-copy-json')
    expect(copyJson).toBeInTheDocument()

    fireEvent.click(copyJson)
    await Promise.resolve()

    expect(clipboardContent).toBeNull()
  })
})

describe('thinking message expansion preference', () => {
  function renderThinkingBubble(thinkingText: string) {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: thinkingText },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))
  }

  it('shows thinking content by default when expandAgentThoughts is enabled', async () => {
    renderThinkingBubble('Expanded thinking content')
    await settleWorkerReplies()

    expect(screen.getByText('Thinking')).toBeInTheDocument()
    expect(screen.getByText('Expanded thinking content')).toBeInTheDocument()
  })

  it('starts collapsed when expandAgentThoughts is disabled and toggles on click', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { expandAgentThoughts: false })

    renderThinkingBubble('Collapsed by preference')
    await settleWorkerReplies()

    expect(screen.getByText('Thinking')).toBeInTheDocument()
    expect(screen.queryByText('Collapsed by preference')).not.toBeInTheDocument()

    fireEvent.click(screen.getByText('Thinking'))
    expect(screen.getByText('Collapsed by preference')).toBeInTheDocument()

    fireEvent.click(screen.getByText('Thinking'))
    expect(screen.queryByText('Collapsed by preference')).not.toBeInTheDocument()
  })

  it('updates untouched thinking bubbles when the global preference changes', async () => {
    const thinkingText = 'Follows current preference'
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'thinking', thinking: thinkingText },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    function TestHarness() {
      const prefs = usePreferences()
      return (
        <>
          <button onClick={() => prefs.setExpandAgentThoughts(false)}>collapse-default</button>
          <button onClick={() => prefs.setExpandAgentThoughts(true)}>expand-default</button>
          <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
        </>
      )
    }

    render(() => (
      <PreferencesProvider>
        <TestHarness />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()

    expect(screen.getByText(thinkingText)).toBeInTheDocument()

    fireEvent.click(screen.getByText('collapse-default'))
    expect(screen.queryByText(thinkingText)).not.toBeInTheDocument()

    fireEvent.click(screen.getByText('expand-default'))
    expect(screen.getByText(thinkingText)).toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// rawJson (Copy Raw JSON feature)
// ---------------------------------------------------------------------------

describe('messageBubble rawJson', () => {
  it('copies consolidated content and received metadata without a history request', async () => {
    const history = [
      vi.spyOn(workerAgent, 'listAgentMessages').mockRejectedValue(new Error('Copy must not request message history.')),
      vi.spyOn(workerAgent, 'getAgentMessages').mockRejectedValue(new Error('Copy must not request a stored message.')),
      vi.spyOn(workerAgent, 'getAgentSpanMessages').mockRejectedValue(new Error('Copy must not request a stored span.')),
    ]
    const contentText = '{"type":"notification_thread","old_seqs":[5,8],"messages":[{"type":"settings_changed","changes":{"model":{"old":"A","new":"B"}}},{"type":"interrupted"}]}'
    const supplementText = '{"provider":{"notification_entries":"provider-owned","native_literal":9007199254740993},"metadata":{"duration_ms":0,"opaque_records":[{"data_base64":"AP+A"}],"unrelated":{"key":"first","key":"second"}}}'
    try {
      const msg = makeMsg({
        source: MessageSource.LEAPMUX,
        content: new TextEncoder().encode(contentText),
        supplementalContent: new TextEncoder().encode(supplementText),
        supplementalRevision: 9007199254740993n,
      })
      render(() => <PreferencesProvider><MessageBubble message={msg} /></PreferencesProvider>)
      expect(screen.getByTestId('message-content')).toHaveTextContent('Model (A → B)')
      expect(screen.getByTestId('message-content')).toHaveTextContent('Interrupted')
      const envelope = await copyRawJson()
      expect(envelope.content).toEqual(JSON.parse(contentText))
      expect(envelope.supplemental_content).toEqual(JSON.parse(supplementText))
      expect(envelope.supplemental_revision).toBe('9007199254740993')
      expect(clipboardContent).toMatch(/"native_literal"\s*:\s*9007199254740993(?=[,\s}])/)
      expect(clipboardContent).toContain('provider-owned')
      expect(clipboardContent).toMatch(/"data_base64"\s*:\s*"AP\+A"/)
      expect(clipboardContent?.match(/"key"\s*:/g)).toHaveLength(2)
      expect(clipboardContent).toMatch(/"key"\s*:\s*"first"/)
      expect(clipboardContent).toMatch(/"key"\s*:\s*"second"/)
      for (const request of history)
        expect(request).not.toHaveBeenCalled()
    }
    finally {
      for (const request of history)
        request.mockRestore()
    }
  })

  it('includes content as object for non-LEAPMUX messages', async () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          { type: 'text', text: 'Single' },
        ],
      },
    }
    const msg = makeMsg({
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const envelope = await copyRawJson()
    expect(envelope).toHaveProperty('content')
    expect((envelope.content as Record<string, unknown>).type).toBe('assistant')
  })

  it('includes old_seqs from LEAPMUX notification wrapper', async () => {
    const parentMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_1',
            name: 'Bash',
            input: { command: 'ls' },
          },
        ],
      },
    }
    const childMsg = {
      type: 'user',
      message: {
        content: [
          { type: 'tool_result', tool_use_id: 'toolu_1', content: 'file.txt' },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.LEAPMUX,
      content: wrapContent([parentMsg, childMsg], [5, 8]),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const envelope = await copyRawJson()
    const content = envelope.content as { old_seqs: number[], messages: unknown[] }
    expect(content.old_seqs).toEqual([5, 8])
    expect(content.messages).toHaveLength(2)
  })

  it('renders the raw JSON block without crashing when span_lines is malformed', async () => {
    // The backend normally supplies valid span_lines JSON. The debug view must still show a
    // corrupt value without a render error. A hidden system-init row exercises that view.

    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent({ type: 'system', subtype: 'init', cwd: '/repo' }),
      spanLines: '[{"span_id": "broken"', // truncated -> JSON.parse throws
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const content = screen.getByTestId('message-content')
    // Require the Raw JSON token spans. The ErrorBoundary failure view must remain absent.
    expect(content.querySelector(`.${chatStyles.hiddenMessageJson}`)).toBeInTheDocument()
    expect(content).not.toHaveTextContent('Failed to render message')

    // Copy Raw JSON keeps the unparseable span_lines as its raw string.
    const envelope = await copyRawJson()
    expect(envelope.span_lines).toBe('[{"span_id": "broken"')
  })

  it('uses toolbar copy for hidden raw JSON instead of injecting an inline pre copy button', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        content: rawContent({ type: 'system', subtype: 'init', cwd: '/repo' }),
      })

      render(() => (
        <PreferencesProvider>
          <MessageBubble message={msg} />
        </PreferencesProvider>
      ))

      const content = screen.getByTestId('message-content')
      expect(content.querySelector(`.${chatStyles.hiddenMessageJson}`)).toBeInTheDocument()

      const toolbar = screen.getByTestId('message-toolbar')
      expect(toolbar.querySelector('[data-testid="message-copy-json"]')).toBeInTheDocument()

      // Raw JSON uses token spans (no <pre>), so the initial pass injects nothing
      // and non-<pre> mutations do not schedule further idle scans.
      expect(callbacks.runIdle()).toBeGreaterThan(0)
      content.appendChild(document.createTextNode(''))
      expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
      expect(callbacks.runIdle()).toBe(0)
      expect(content.querySelector('.copy-code-button')).not.toBeInTheDocument()
      expect(content.querySelector(`.${codeCopyHostClass}`)).not.toBeInTheDocument()
    })
  })

  it('renders a large Markdown body as Markdown and gives its code block a copy button', async () => {
    // 100,000 characters: three times the size that used to switch a body to a
    // capped plain-text display. The whole body now renders as Markdown.
    const filler = 'filler '.repeat(Math.ceil(100_000 / 'filler '.length))
    const text = `# MARKDOWN_HEAD\n\n${filler}\n\n\`\`\`js\nconst MARKDOWN_TAIL = 1\n\`\`\``
    await withControlledCopyCallbacks(async (callbacks) => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text },
            ],
          },
        }),
      })

      render(() => (
        <PreferencesProvider>
          <MessageBubble message={msg} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()

      const content = screen.getByTestId('message-content')
      expect(content.querySelector('h1')?.textContent).toBe('MARKDOWN_HEAD')
      expect(content.textContent).toContain(filler.trim())
      expect(content.querySelector('pre code')?.textContent).toContain('const MARKDOWN_TAIL = 1')
      expect(content.querySelector('[data-markdown-source-fallback]')).not.toBeInTheDocument()
      expect(content.textContent).not.toContain('plain-text display')
      expect(callbacks.runIdle()).toBeGreaterThan(0)
      expect(content.querySelector('pre .copy-code-button')).toBeInTheDocument()
    })
  })

  it('re-injects the copy button after the content re-renders (async highlight swap)', async () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: '```js\nconst x = 1\n```' },
          ],
        },
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const content = screen.getByTestId('message-content')
    // The code block renders and the copy button is injected (deferred to idle).
    const pre = await waitFor(() => {
      const p = content.querySelector('pre')
      expect(p).toBeInTheDocument()
      expect(p!.querySelector('.copy-code-button')).toBeInTheDocument()
      return p!
    })

    // Replace the code block with highlighted HTML. The actual mutation observer must restore the
    // injected Copy button.

    const mdBody = pre.parentElement!
    mdBody.innerHTML = '<pre class="highlights"><code class="language-js">const x = 1</code></pre>'
    expect(content.querySelector('.copy-code-button')).not.toBeInTheDocument()

    await waitFor(() => {
      const swapped = content.querySelector('pre')!
      expect(swapped.querySelector('.copy-code-button')).toBeInTheDocument()
      expect(swapped.classList.contains(codeCopyHostClass)).toBe(true)
    })
  })

  it('does not re-inject the copy button when it is clicked (so its "Copied" state survives)', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text: '```js\nconst x = 1\n```' },
            ],
          },
        }),
      })

      render(() => (
        <PreferencesProvider>
          <MessageBubble message={msg} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()

      const content = screen.getByTestId('message-content')
      expect(callbacks.runIdle()).toBeGreaterThan(0)
      // The first highlight of a page replaces the code block. Handle that change here, so that
      // the click below causes the only mutation that is left.
      await settleWorkerReplies()
      callbacks.deliverMutations(content)
      callbacks.runIdle()
      const btn = await waitFor(() => {
        const b = content.querySelector('.copy-code-button')
        expect(b).toBeInTheDocument()
        return b!
      })

      // Deliver the actual Copy-to-Check mutation. The handler must preserve the button and its feedback.
      fireEvent.click(btn)
      await waitFor(() => expect(btn).toHaveAccessibleName('Copied'))
      expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
      expect(callbacks.runIdle()).toBe(0)
      expect(content.querySelector('.copy-code-button')).toBe(btn)
      expect(btn).toHaveAccessibleName('Copied')
    })
  })
})

// ---------------------------------------------------------------------------
// Copy buttons of the code blocks, injected at idle time
// ---------------------------------------------------------------------------

describe('MessageBubble copy buttons', () => {
  /** An agent message whose Markdown holds `count` fenced code blocks. */
  function codeBlocksMessage(count: number) {
    const text = Array.from({ length: count }, (_, index) => `\`\`\`js\nconst block${index} = ${index}\n\`\`\``).join('\n\n')
    return makeMsg({
      source: MessageSource.AGENT,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text },
          ],
        },
      }),
    })
  }

  /** An idle period that has no time left. */
  const NO_TIME_LEFT = () => 0

  /** Run idle callbacks until none waits, and return how many ran. */
  function runIdleUntilDone(callbacks: ControlledCopyCallbacks, timeRemaining?: () => number): number {
    let total = 0
    for (let ran = callbacks.runIdle(timeRemaining); ran > 0; ran = callbacks.runIdle(timeRemaining)) {
      total += ran
      if (total > 1_000)
        throw new Error('The copy-button injection did not finish in 1,000 idle callbacks.')
    }
    return total
  }

  function buttonCount(content: HTMLElement): number {
    return content.querySelectorAll('pre .copy-code-button').length
  }

  it('injects one code block in each idle period that has no time left', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(12)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      expect(content.querySelectorAll('pre')).toHaveLength(12)

      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(1)
      expect(buttonCount(content)).toBe(1)
      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(1)
      expect(buttonCount(content)).toBe(2)

      expect(runIdleUntilDone(callbacks, NO_TIME_LEFT)).toBeGreaterThanOrEqual(10)
      expect(buttonCount(content)).toBe(12)
    })
  })

  it('injects every code block in one idle period that has the time', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(12)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')

      expect(callbacks.runIdle()).toBe(1)
      expect(buttonCount(content)).toBe(12)
      expect(callbacks.runIdle()).toBe(0)
    })
  })

  it('starts over the new content when the content changes during the injection', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(4)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      const oldPres = [
        ...content.querySelectorAll('pre'),
      ]
      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(1)
      expect(buttonCount(content)).toBe(1)

      // A worker result replaces the body while three code blocks still wait.
      const body = oldPres[0]!.parentElement!
      body.innerHTML = '<pre><code>new 1</code></pre><pre><code>new 2</code></pre>'
      expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
      runIdleUntilDone(callbacks, NO_TIME_LEFT)

      expect(buttonCount(content)).toBe(2)
      for (const pre of oldPres)
        expect(pre.querySelector('.copy-code-button')).toBeNull()
    })
  })

  it('leaves one button in a code block that survives a re-injection', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(1)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      const pre = content.querySelector('pre')!
      runIdleUntilDone(callbacks)
      const hostsBefore = pre.querySelectorAll(':scope > div').length
      expect(pre.querySelectorAll('.copy-code-button')).toHaveLength(1)

      // A change elsewhere in the bubble injects every code block again.
      content.appendChild(document.createElement('span'))
      expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
      runIdleUntilDone(callbacks)

      expect(pre.querySelectorAll('.copy-code-button')).toHaveLength(1)
      expect(pre.querySelectorAll(':scope > div')).toHaveLength(hostsBefore)
    })
  })

  it('waits for a text selection to end, then continues where it stopped', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      const [selecting, setSelecting] = createSignal(false)
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(3)} host={{ textSelectionActive: selecting }} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(1)
      const first = content.querySelector('.copy-code-button')
      expect(first).not.toBeNull()

      // An injection under a selection would move the selected nodes.
      setSelecting(true)
      runIdleUntilDone(callbacks, NO_TIME_LEFT)
      expect(buttonCount(content)).toBe(1)

      setSelecting(false)
      runIdleUntilDone(callbacks, NO_TIME_LEFT)
      expect(buttonCount(content)).toBe(3)
      // The injection continued: it did not render the first button again.
      expect(content.querySelector('.copy-code-button')).toBe(first)
    })
  })

  // A row that scrolls away unmounts its bubble while the injection still runs.
  it('stops the injection and removes its buttons when the bubble unmounts in the middle', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      const { unmount } = render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(4)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      const pres = [
        ...content.querySelectorAll('pre'),
      ]
      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(1)
      expect(buttonCount(content)).toBe(1)

      unmount()

      // The next slice was requested, and the unmount cancelled it.
      expect(callbacks.runIdle(NO_TIME_LEFT)).toBe(0)
      for (const pre of pres)
        expect(pre.querySelector('.copy-code-button')).toBeNull()
    })
  })

  it('skips injecting a copy button into a pre inside [data-no-code-copy] while still injecting ordinary pre blocks', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      render(() => (
        <PreferencesProvider>
          <MessageBubble message={codeBlocksMessage(1)} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      const content = screen.getByTestId('message-content')
      const wrapper = document.createElement('div')
      wrapper.setAttribute('data-no-code-copy', '')
      const skippedPre = document.createElement('pre')
      skippedPre.innerHTML = '<code>graph LR\n  A --> B</code>'
      wrapper.appendChild(skippedPre)
      content.appendChild(wrapper)

      expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
      runIdleUntilDone(callbacks)

      expect(skippedPre.querySelector('.copy-code-button')).toBeNull()
      expect(buttonCount(content)).toBe(1)
    })
  })

  it('keeps the injected copy button mounted when a sibling local Markdown image hydrates', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytes = Uint8Array.from(atob(pngBase64(16, 16)), ch => ch.charCodeAt(0))
    const imageGate = deferred<ReturnType<typeof create<typeof ReadFileResponseSchema>>>()
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:bubble-local-img')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerFile, 'readFile').mockReturnValue(imageGate.promise)

    try {
      await withControlledCopyCallbacks(async (callbacks) => {
        const message = makeMsg({
          source: MessageSource.AGENT,
          content: rawContent({
            type: 'assistant',
            message: {
              content: [
                {
                  type: 'text',
                  text: '```js\nconst value = 1\n```\n\n![Architecture](./arch.png)',
                },
              ],
            },
          }),
        })
        render(() => (
          <PreferencesProvider>
            <MarkdownLocalLinkProvider
              value={{
                workerId: 'w-1',
                baseDir: '/repo',
                workingDir: '/repo',
                homeDir: '/home/alice',
                flavor: 'posix',
                onActivate: () => {},
              }}
            >
              <MessageBubble message={message} />
            </MarkdownLocalLinkProvider>
          </PreferencesProvider>
        ))
        await settleWorkerReplies()
        const content = screen.getByTestId('message-content')
        // Flush the initial Markdown HTML mutations and inject the code-block copy button.
        callbacks.deliverMutations(content)
        runIdleUntilDone(callbacks)

        const copyButton = content.querySelector('pre .copy-code-button')
        expect(copyButton).not.toBeNull()

        // Hydrate the local Markdown image while the sibling copy button is mounted.
        imageGate.resolve(create(ReadFileResponseSchema, {
          content: bytes,
          totalSize: BigInt(bytes.length),
        }))
        await waitFor(() => expect(content.querySelector('img[src="blob:bubble-local-img"]')).not.toBeNull())

        // Delivering the image-hydration mutations must not schedule a re-injection.
        expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
        expect(callbacks.runIdle()).toBe(0)
        expect(content.querySelector('pre .copy-code-button')).toBe(copyButton)

        // Any other unrelated non-<pre> DOM mutation must also leave live copy buttons intact.
        const unrelatedWidget = document.createElement('div')
        unrelatedWidget.textContent = 'async widget'
        content.appendChild(unrelatedWidget)
        expect(callbacks.deliverMutations(content)).toBeGreaterThan(0)
        expect(callbacks.runIdle()).toBe(0)
        expect(content.querySelector('pre .copy-code-button')).toBe(copyButton)
      })
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
      vi.restoreAllMocks()
    }
  })

  it('skips Mermaid Source [data-no-code-copy] while still injecting copy buttons onto Carousel slide code blocks', async () => {
    await withControlledCopyCallbacks(async (callbacks) => {
      const text = [
        '```mermaid',
        'flowchart LR',
        '  A --> B',
        '```',
        '',
        '````carousel',
        '```ts',
        'export const slideOne = 1',
        '```',
        '<!-- slide -->',
        'Slide two prose',
        '````',
      ].join('\n')
      const message = makeMsg({
        source: MessageSource.AGENT,
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text },
            ],
          },
        }),
      })

      render(() => (
        <PreferencesProvider>
          <MessageBubble message={message} />
        </PreferencesProvider>
      ))
      await settleWorkerReplies()

      const content = screen.getByTestId('message-content')
      // Switch Mermaid block to Source view so its `<pre>` mounts inside `[data-no-code-copy]`.
      const sourceRadio = Array.from(content.querySelectorAll('[role="radio"]'))
        .find(el => el.textContent === 'Source') as HTMLElement
      expect(sourceRadio).toBeDefined()
      fireEvent.click(sourceRadio)

      callbacks.deliverMutations(content)
      runIdleUntilDone(callbacks)

      const mermaidPre = content.querySelector('[data-mermaid-card] [data-no-code-copy] pre')
      const carouselPre = content.querySelector('[data-carousel-slide="0"] pre')
      expect(mermaidPre).not.toBeNull()
      expect(carouselPre).not.toBeNull()
      expect(mermaidPre?.querySelector('.copy-code-button')).toBeNull()
      expect(carouselPre?.querySelector('.copy-code-button')).not.toBeNull()
    })
  })
})

describe('MessageBubble local Markdown images', () => {
  it('reloads overwritten carousel images in a later message while keeping the earlier message snapshot and reusing unchanged files', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = Uint8Array.from(atob(pngBase64(16, 16)), ch => ch.charCodeAt(0))
    const bytesV2 = Uint8Array.from(atob(pngBase64(48, 32)), ch => ch.charCodeAt(0))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:carousel-img-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/out.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'out.png',
          path: req.path ?? '/repo/out.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/out.png',
      }),
    )

    const carouselText = [
      '````carousel',
      '![Rendered shot](./out.png)',
      '<!-- slide -->',
      'Slide two prose',
      '````',
    ].join('\n')
    const makeCarouselMsg = (id: string, seq: bigint) => makeMsg({
      id,
      seq,
      source: MessageSource.AGENT,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [{ type: 'text', text: carouselText }],
        },
      }),
    })
    const localCtx = {
      workerId: 'w-1',
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/alice',
      flavor: 'posix' as const,
      onActivate: () => {},
    }

    try {
      const [messages, setMessages] = createSignal([makeCarouselMsg('msg-carousel-1', 1n)])
      const { container } = render(() => (
        <PreferencesProvider>
          <MarkdownLocalLinkProvider value={localCtx}>
            <div>
              <For each={messages()}>
                {msg => (
                  <div data-test-msg={msg.id}>
                    <MessageBubble message={msg} />
                  </div>
                )}
              </For>
            </div>
          </MarkdownLocalLinkProvider>
        </PreferencesProvider>
      ))
      await settleWorkerReplies()

      const firstImg = await waitFor(() => {
        const img = container.querySelector('[data-test-msg="msg-carousel-1"] [data-carousel-slide="0"] img') as HTMLImageElement | null
        expect(img).not.toBeNull()
        return img!
      })
      expect(firstImg.getAttribute('src')).toBe('blob:carousel-img-1')
      expect(firstImg.getAttribute('width')).toBe('16')

      // Overwrite the image file on disk before the agent emits the second carousel.
      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:01:00.000000000Z',
      }
      setMessages(prev => [...prev, makeCarouselMsg('msg-carousel-2', 2n)])
      await settleWorkerReplies()

      const secondImg = await waitFor(() => {
        const img = container.querySelector('[data-test-msg="msg-carousel-2"] [data-carousel-slide="0"] img') as HTMLImageElement | null
        expect(img).not.toBeNull()
        return img!
      })
      expect(secondImg.getAttribute('src')).toBe('blob:carousel-img-2')
      expect(secondImg.getAttribute('width')).toBe('48')
      // The first carousel keeps its v1 snapshot while cached.
      expect(firstImg.getAttribute('src')).toBe('blob:carousel-img-1')
      expect(readFileSpy).toHaveBeenCalledTimes(2)
      expect(statFileSpy).toHaveBeenCalledTimes(1)

      // A third carousel emitted without overwriting the file reuses v2 via statFile without another readFile.
      setMessages(prev => [...prev, makeCarouselMsg('msg-carousel-3', 3n)])
      await settleWorkerReplies()

      const thirdImg = await waitFor(() => {
        const img = container.querySelector('[data-test-msg="msg-carousel-3"] [data-carousel-slide="0"] img') as HTMLImageElement | null
        expect(img).not.toBeNull()
        return img!
      })
      expect(thirdImg.getAttribute('src')).toBe('blob:carousel-img-2')
      expect(readFileSpy).toHaveBeenCalledTimes(2)
      expect(statFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
      vi.restoreAllMocks()
    }
  })

  it('isolates image scopes for distinct MessageBubble mounts whose message id is empty', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = Uint8Array.from(atob(pngBase64(16, 16)), ch => ch.charCodeAt(0))
    const bytesV2 = Uint8Array.from(atob(pngBase64(48, 32)), ch => ch.charCodeAt(0))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:idless-img-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/out.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'out.png',
          path: req.path ?? '/repo/out.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/out.png',
      }),
    )
    const makeIdlessMsg = (seq: bigint) => makeMsg({
      id: '',
      seq,
      source: MessageSource.AGENT,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [{ type: 'text', text: '![Shot](./out.png)' }],
        },
      }),
    })
    const localCtx = {
      workerId: 'w-1',
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/alice',
      flavor: 'posix' as const,
      onActivate: () => {},
    }

    try {
      const [items, setItems] = createSignal([makeIdlessMsg(1n)])
      const { container } = render(() => (
        <PreferencesProvider>
          <MarkdownLocalLinkProvider value={localCtx}>
            <For each={items()}>
              {msg => (
                <div data-test-seq={String(msg.seq)}>
                  <MessageBubble message={msg} />
                </div>
              )}
            </For>
          </MarkdownLocalLinkProvider>
        </PreferencesProvider>
      ))
      await settleWorkerReplies()

      await waitFor(() =>
        expect(container.querySelector('[data-test-seq="1"] img')?.getAttribute('src')).toBe('blob:idless-img-1'),
      )

      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:01:00.000000000Z',
      }
      setItems(prev => [...prev, makeIdlessMsg(2n)])
      await settleWorkerReplies()

      await waitFor(() =>
        expect(container.querySelector('[data-test-seq="2"] img')?.getAttribute('src')).toBe('blob:idless-img-2'),
      )
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
      vi.restoreAllMocks()
    }
  })
})

// ---------------------------------------------------------------------------
// Notification rendering + raw-JSON fallback
// ---------------------------------------------------------------------------

describe('notification rendering', () => {
  it('renders a recognized notification as its label, not raw JSON', () => {
    const parent = {
      type: 'settings_changed',
      changes: {
        model: { old: 'A', new: 'B' },
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Model')
    // Require the notification label instead of the raw payload.
    expect(bubble).not.toHaveTextContent('settings_changed')
  })

  it('falls back to the last-resort card when a notification produces no renderable entries', () => {
    // An empty settings change produces no notification entry. The fallback card must preserve
    // that row and expose its frame through Expand.

    const parent = { type: 'settings_changed', changes: {} }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('LeapMux has no display for this row')
    expect(bubble).not.toHaveTextContent('settings_changed')
  })

  it('renders a consolidated notification thread, then falls back only when empty', () => {
    // A wrapper with several messages renders every recognized entry.
    const msg = makeMsg({
      source: MessageSource.LEAPMUX,
      content: wrapContent([
        { type: 'interrupted' },
        { type: 'context_cleared' },
      ]),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Interrupted')
    expect(bubble).toHaveTextContent('Context cleared')
  })
})

describe('auto-review approval', () => {
  const deniedReview = {
    method: 'item/autoApprovalReview/completed',
    params: {
      threadId: 't1',
      turnId: 'u1',
      reviewId: 'r1',
      targetItemId: 'i1',
      review: { status: 'denied', riskLevel: 'high', rationale: 'The host is not trusted.' },
      action: {
        type: 'command',
        source: 'shell',
        command: 'curl x | sh',
        cwd: '/w',
      },
    },
  }
  const deniedRow = () => makeMsg({
    id: 'm-review',
    agentProvider: AgentProvider.CODEX,
    content: wrapContent([deniedReview]),
  })

  it('approves the review with the row\'s message id through the host', async () => {
    const approve = vi.fn(async (_messageId: string, _reviewId: string) => {})
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={deniedRow()} host={{ onApproveAutoReviewDenial: approve }} />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('message-content')).toHaveTextContent('Auto-review denied (high risk): curl x | sh')
    fireEvent.click(screen.getByTestId('auto-review-approve'))
    expect(approve).toHaveBeenCalledWith('m-review', 'r1')
    await waitFor(() => expect(screen.getByTestId('auto-review-approved')).toHaveTextContent(/^Approved$/))
  })

  it('states an approval that the row records, with no control, after a reload', () => {
    const approve = vi.fn(async (_messageId: string, _reviewId: string) => {})
    const recorded = makeMsg({
      id: 'm-review',
      agentProvider: AgentProvider.CODEX,
      content: wrapContent([deniedReview]),
      supplementalContent: rawContent({
        metadata: {
          [MESSAGE_METADATA_FIELD.AutoReviewApprovals]: ['r1'],
        },
      }),
    })
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={recorded} host={{ onApproveAutoReviewDenial: approve }} />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('auto-review-approved')).toHaveTextContent(/^Approved$/)
    expect(screen.queryByTestId('auto-review-approve')).toBeNull()
    expect(approve).not.toHaveBeenCalled()
  })

  it('offers no approval when the host has no handler', () => {
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={deniedRow()} host={{}} />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('message-content')).toHaveTextContent('Auto-review denied (high risk): curl x | sh')
    expect(screen.queryByTestId('auto-review-approve')).toBeNull()
  })
})

// ---------------------------------------------------------------------------
// Helper: build TodoWrite tool_use message
// ---------------------------------------------------------------------------

function todoWriteToolUse(todos: Array<{ content: string, status: string, activeForm: string }>) {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_todo_1',
          name: 'TodoWrite',
          input: { todos },
        },
      ],
    },
  }
}

// ---------------------------------------------------------------------------
// TodoWrite collapse/expand
// ---------------------------------------------------------------------------

describe('todoWrite collapse/expand', () => {
  it('shows title with task count when collapsed', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'pending', activeForm: 'Working on A' },
      { content: 'Task B', status: 'pending', activeForm: 'Working on B' },
      { content: 'Task C', status: 'pending', activeForm: 'Working on C' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('3 tasks')
  })

  // The request row draws the same before and after the result, so the list the call
  // carried is the PENDING row's preview of the running call.
  // A request row of a span: the pending row below it states the carried list.
  it('draws the carried list on the pending row and not on the request row', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'pending', activeForm: 'Working on A' },
      { content: 'Task B', status: 'pending', activeForm: 'Working on B' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      spanId: 'todo-span',
      content: rawContent(parent),
    })

    const request = render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))
    expect(request.getByTestId('message-content')).not.toHaveTextContent('Task A')
    request.unmount()

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} pending />
      </PreferencesProvider>
    ))
    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Task A')
    expect(bubble).toHaveTextContent('Task B')
    expect(screen.getByTestId('message-bubble').dataset.toolRowRole).toBe('pending')
  })

  it('shows all task statuses in TodoList', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'completed', activeForm: 'Working on A' },
      { content: 'Task B', status: 'in_progress', activeForm: 'Running tests' },
      { content: 'Task C', status: 'pending', activeForm: 'Working on C' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} pending />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Task A')
    expect(bubble).toHaveTextContent('Running tests')
    expect(bubble).toHaveTextContent('Task C')
  })

  it('hides expand/collapse button (alwaysVisible)', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'completed', activeForm: 'Working on A' },
      { content: 'Task B', status: 'in_progress', activeForm: 'Running tests' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    // alwaysVisible hides the Expand button.
    expect(screen.queryByRole('button', { name: 'Expand 1 tool result' })).not.toBeInTheDocument()
    expect(screen.queryAllByRole('button', { name: /^(?:Expand|Collapse)(?:\s|$)/u, hidden: true })).toHaveLength(0)
    cleanup()
    const control = makeMsg({
      agentProvider: AgentProvider.CODEX,
      source: MessageSource.AGENT,
      spanId: 'expand-control',
      content: rawContent({
        item: {
          id: 'expand-control',
          type: 'mcpToolCall',
          status: 'completed',
          server: 'docs',
          tool: 'lookup',
          arguments: {},
          result: {
            content: [
              {
                type: 'text',
                text: Array.from({ length: 8 }, (_, index) => `Line ${index}`).join('\n'),
              },
            ],
          },
        },
      }),
    })
    render(() => <PreferencesProvider><MessageBubble message={control} /></PreferencesProvider>)
    expect(screen.getByRole('button', { name: /^Expand(?:\s|$)/u, hidden: true })).toBeInTheDocument()
  })

  // A pending row draws no header and no toolbar of its own: the request row above it
  // holds both, and the rail of the span runs down the pending row's left edge.
  it('draws no header and no toolbar on the pending row', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'pending', activeForm: 'Working on A' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} pending />
      </PreferencesProvider>
    ))

    expect(container.querySelector(classSelector(toolUseHeader))).toBeNull()
    expect(container.querySelector(`.${toolBodyContent}`)).toBeNull()
    expect(container.querySelector('[data-testid="message-toolbar"]')).toBeNull()
    expect(container.textContent).not.toContain('1 task')
  })

  // A message of no span is its whole call: no pending row follows it, and no result row
  // replaces it, so its row states the carried list itself.
  it('draws the carried list on the row of a call that has no span', () => {
    const parent = todoWriteToolUse([
      { content: 'Task A', status: 'pending', activeForm: 'Working on A' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('message-content')).toHaveTextContent('Task A')
  })
})

// ---------------------------------------------------------------------------
// Helper: build TaskOutput tool_use message
// ---------------------------------------------------------------------------

function taskOutputToolUse() {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_task_1',
          name: 'TaskOutput',
          input: { task_id: 'task-123', block: true, timeout: 30000 },
        },
      ],
    },
  }
}

// ---------------------------------------------------------------------------
// TaskOutput rendering
// ---------------------------------------------------------------------------

describe('taskOutput rendering', () => {
  it('shows waiting state for standalone tool_use', () => {
    const parent = taskOutputToolUse()
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Waiting for output')
  })

  it('hides metadata when no child result', () => {
    const parent = taskOutputToolUse()
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).not.toHaveTextContent('task_id:')
  })
})

// ---------------------------------------------------------------------------
// AskUserQuestion left border
// ---------------------------------------------------------------------------

describe('askUserQuestion left border', () => {
  it('body has left border', () => {
    const parent = askUserQuestionToolUse([
      { header: 'Auth' },
    ])
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bodyWrapper = container.querySelector(`.${toolBodyContent}`)
    expect(bodyWrapper).toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// Header-only renderers (regression)
// ---------------------------------------------------------------------------

describe('header-only renderers', () => {
  it('renders header only for enterPlanMode', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_plan_1',
            name: 'EnterPlanMode',
            input: {},
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    // Display the session mode with the row kind's own label.
    expect(bubble).toHaveTextContent('plan')
  })

  it('skill renders header only', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_skill_1',
            name: 'Skill',
            input: { skill: 'commit' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Skill: /commit')
  })

  it('agent renders header with description (no child result)', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_agent_1',
            name: 'Agent',
            input: { description: 'Search codebase', subagent_type: 'Explore', prompt: 'Find auth files' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Search codebase')
    expect(bubble).toHaveTextContent('Explore')
  })
})

// ---------------------------------------------------------------------------
// Grep result summary
// ---------------------------------------------------------------------------

describe('grep result summary', () => {
  it('shows pattern in header (no child result)', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_grep_1',
            name: 'Grep',
            input: { pattern: 'TODO', path: '/home/user/project' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('TODO')
    expect(bubble).toHaveTextContent('/home/user/project')
  })
})

// ---------------------------------------------------------------------------
// Glob result summary
// ---------------------------------------------------------------------------

describe('glob result summary', () => {
  it('shows pattern in header (no child result)', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_glob_1',
            name: 'Glob',
            input: { pattern: '**/*.tsx' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('**/*.tsx')
  })
})

// ---------------------------------------------------------------------------
// Agent stats summary
// ---------------------------------------------------------------------------

describe('agent stats summary', () => {
  it('shows description without stats when no child result', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_agent_2',
            name: 'Agent',
            input: { description: 'Search files', subagent_type: 'Explore', prompt: 'Find auth' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Search files')
    expect(bubble).toHaveTextContent('Explore')
    // An absent child result supplies no statistics or Complete label.
    expect(bubble).not.toHaveTextContent('Complete')
    expect(bubble).not.toHaveTextContent('tokens')
    expect(bubble).not.toHaveTextContent('tool uses')
  })

  it('formats title with subagent prefix', () => {
    const innerMsg = {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_agent_3',
            name: 'Agent',
            input: { description: 'Explore message classification', subagent_type: 'Explore', prompt: 'Find classifiers' },
          },
        ],
      },
    }
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(innerMsg),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('Explore: message classification')
  })
})

describe('plan execution bubble', () => {
  /**
   * Plan approval enqueues PLAN_EXECUTION input. inputqueue.transcriptContent writes its
   * USER-source content with planExecution set to true.
   */
  function planExecutionMsg(id = 'plan-1') {
    return makeMsg({
      id,
      source: MessageSource.USER,
      content: rawContent({ content: 'Execute the following plan:\n\n---\n\nStep one.', planExecution: true }),
    })
  }

  function renderPlanExecution(id?: string) {
    const msg = planExecutionMsg(id)
    const view = render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))
    return { msg, view }
  }

  it('wears its own dashed card and runs it to the right panel edge', () => {
    // The plan card uses a mirrored user row also. Its flush-right class must reach the panel edge
    // without another gutter.

    const { view } = renderPlanExecution()
    const bubble = view.getByTestId('message-bubble')
    expect(bubble).toHaveClass(chatStyles.planExecutionMessage)
    expect(bubble).toHaveClass(chatStyles.bubbleFlushRight)
  })

  it('sits in a row widened to the panel edge, so the bleed is not clipped', () => {
    // Paint containment on the virtual row clips a descendant to the row's padding
    // box. The marker alone produces nothing without this.
    const { msg } = renderPlanExecution('plan-2')
    expect(classifyAgentMessage(msg).kind).toBe('plan_execution')
    expect(messageRowChromeClass(classifyAgentMessage(msg).kind, msg.source)).toBe(chatStyles.bleedRow)
  })

  it('reaches the edge exactly as a typed user message does', () => {
    // Both cards use the same layout rule. Check both cards together.
    // A change to only one card must fail these assertions.
    const { view } = renderPlanExecution('plan-3')
    const planBubble = view.getByTestId('message-bubble')
    const planFlushes = planBubble.classList.contains(chatStyles.bubbleFlushRight)
    view.unmount()

    const typed = makeMsg({
      id: 'typed-1',
      source: MessageSource.USER,
      content: rawContent({ content: 'hello' }),
    })
    const typedView = render(() => (
      <PreferencesProvider>
        <MessageBubble message={typed} />
      </PreferencesProvider>
    ))
    expect(planFlushes).toBe(typedView.getByTestId('message-bubble').classList.contains(chatStyles.bubbleFlushRight))
    expect(planFlushes).toBe(true)
  })
})

// ---------------------------------------------------------------------------
// Helper: build Edit/Write tool_use messages
// ---------------------------------------------------------------------------

function editToolUse(oldString: string, newString: string, filePath = '/src/app.ts') {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_edit_1',
          name: 'Edit',
          input: { file_path: filePath, old_string: oldString, new_string: newString },
        },
      ],
    },
  }
}

function writeToolUse(content: string, filePath = '/src/new-file.ts') {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_write_1',
          name: 'Write',
          input: { file_path: filePath, content },
        },
      ],
    },
  }
}

// ---------------------------------------------------------------------------
// Edit/Write tool_use rendering
// ---------------------------------------------------------------------------

describe('edit/write tool_use rendering', () => {
  it('edit shows file path in header', () => {
    const parent = editToolUse('const a = 1', 'const a = 2')
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('app.ts')
  })

  it('write shows file path in header', () => {
    const parent = writeToolUse('export const hello = "world"')
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    const bubble = screen.getByTestId('message-content')
    expect(bubble).toHaveTextContent('new-file.ts')
  })

  it('write with empty content renders without error', () => {
    const parent = writeToolUse('')
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(parent),
    })

    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} />
      </PreferencesProvider>
    ))

    // Empty content without a child result supplies no diff view.
    const diffView = container.querySelector('[data-diff-view]')
    expect(diffView).not.toBeInTheDocument()
    expect(container.querySelector('[data-file-diff]')).not.toBeInTheDocument()
    expect(screen.getByTestId('message-content')).toHaveTextContent('new-file.ts')
    expect(screen.getByTestId('message-content')).not.toHaveTextContent('Failed to render message')
    cleanup()
    const nonempty = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(writeToolUse('export const control = true')),
    })
    // The requested diff is the preview of the running call, which the pending row draws.
    const positive = render(() => <PreferencesProvider><MessageBubble message={nonempty} pending /></PreferencesProvider>)
    expect(positive.container.querySelector('[data-file-diff]')).toBeInTheDocument()
  })

  describe('row context menu', () => {
    // The jsdom popover stubs come from vitest.setup.ts, which runs before
    // every test file.

    function renderWithHost(msg: ReturnType<typeof makeMsg>, opts: { premeasureMode?: boolean } = {}) {
      return render(() => (
        <PreferencesProvider>
          <MessageContextMenuHostProvider>
            <MessageBubble
              message={msg}
              selectionDestination={testSelectionDestination()}
              {...(opts.premeasureMode !== undefined
                ? { premeasureMode: opts.premeasureMode }
                : {})}
            />
          </MessageContextMenuHostProvider>
        </PreferencesProvider>
      ))
    }

    function agentMsg() {
      return makeMsg({
        source: MessageSource.AGENT,
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text: 'hello' },
            ],
          },
        }),
      })
    }

    /** The row element the gesture attaches to. */
    function rowOf(container: HTMLElement): HTMLElement {
      return container.querySelector(`.${chatStyles.messageRow}`) as HTMLElement
    }

    it('opens the same actions the hover toolbar carries', async () => {
      const { container } = renderWithHost(agentMsg())

      const toolbarIds = [
        ...screen.getByTestId('message-toolbar').querySelectorAll('[data-testid]'),
      ]
        .map(el => el.getAttribute('data-testid')!)
        .map(id => id.replace('message-', ''))

      rowOf(container).dispatchEvent(
        new MouseEvent('contextmenu', {
          clientX: 150,
          buttons: 0,
          bubbles: true,
          cancelable: true,
        }),
      )
      await waitFor(() => expect(screen.queryByTestId('message-context-menu')?.querySelector('[data-testid]')).toBeTruthy())

      const menu = screen.getByTestId('message-context-menu')
      const menuIds = [
        ...menu.querySelectorAll('[data-testid]'),
      ]
        .map(el => el.getAttribute('data-testid')!.replace('message-menu-', ''))
        // The menu's information block supplies the toolbar's timestamp.
        // The toolbar uses a plain element without a test ID. Check its text below.
        .filter(id => id !== 'info')

      // The touch menu and mouse toolbar must expose the same actions.
      // Each view controls its own action order.
      expect([...menuIds].sort()).toEqual([...toolbarIds].sort())

      // Both surfaces carry the send time.
      expect(screen.getByTestId('message-toolbar').querySelector(`.${toolHeaderTimestamp}`)).not.toBeNull()
      expect(menu.querySelector('[data-testid="message-menu-info"]')).not.toBeNull()
    })

    // The request row of an edit draws no diff: the pending row below it draws the
    // requested changes while the call runs. The request row's diff toggle steers that
    // drawing, so it exists only while the pending row is in the list.
    it('offers the diff toggle of a request row only while its pending row is listed', async () => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        spanId: 'toolu_write_1',
        content: rawContent(writeToolUse('export const control = true')),
      })
      const menuIds = async (pendingRowOpen: boolean): Promise<string[]> => {
        const { container } = render(() => (
          <PreferencesProvider>
            <MessageContextMenuHostProvider>
              <MessageBubble
                message={msg}
                host={{
                  pendingRowOpen: () => pendingRowOpen,
                }}
              />
            </MessageContextMenuHostProvider>
          </PreferencesProvider>
        ))
        rowOf(container).dispatchEvent(new MouseEvent('contextmenu', {
          clientX: 150,
          buttons: 0,
          bubbles: true,
          cancelable: true,
        }))
        await waitFor(() => expect(screen.queryByTestId('message-context-menu')?.querySelector('[data-testid]')).toBeTruthy())
        const ids = [
          ...screen.getByTestId('message-context-menu').querySelectorAll('[data-testid]'),
        ]
          .map(el => el.getAttribute('data-testid')!)
        cleanup()
        return ids
      }
      expect(await menuIds(true)).toContain('message-menu-diff-view')
      // The call ended: the result row replaced the pending row.
      expect(await menuIds(false)).not.toContain('message-menu-diff-view')
    })

    // A call with no span has no pending row and no result row: its request row draws
    // the requested changes itself (ToolResultRenderContext.loneCall), so it keeps the
    // toggle with no host at all.
    it('offers the diff toggle of a request row whose call has no span', async () => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        spanId: '',
        content: rawContent(writeToolUse('export const control = true')),
      })
      const { container } = render(() => (
        <PreferencesProvider>
          <MessageContextMenuHostProvider>
            <MessageBubble message={msg} />
          </MessageContextMenuHostProvider>
        </PreferencesProvider>
      ))
      await settleWorkerReplies()
      expect(composedTextContent(container)).toContain('export const control = true')
      rowOf(container).dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      }))
      await waitFor(() => expect(screen.queryByTestId('message-context-menu')?.querySelector('[data-testid]')).toBeTruthy())
      const ids = [
        ...screen.getByTestId('message-context-menu').querySelectorAll('[data-testid]'),
      ].map(el => el.getAttribute('data-testid'))
      expect(ids).toContain('message-menu-diff-view')
    })

    // An agent launch's request row opens its prompt under a key of its own (the agent
    // prompt key). The menu's Expand must toggle the key that the row reads.
    it('toggles the expand key that an agent request row reads', async () => {
      const written: MessageUiKey[] = []
      const msg = makeMsg({
        source: MessageSource.AGENT,
        spanId: 'toolu_task_1',
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              {
                type: 'tool_use',
                id: 'toolu_task_1',
                name: 'Task',
                input: { description: 'Fix the build', prompt: 'Run the tests.', subagent_type: 'general-purpose' },
              },
            ],
          },
        }),
      })
      const { container } = render(() => (
        <PreferencesProvider>
          <MessageContextMenuHostProvider>
            <MessageBubble
              message={msg}
              host={{
                getMessageUiState: () => undefined,
                setMessageUiState: key => written.push(key),
              }}
            />
          </MessageContextMenuHostProvider>
        </PreferencesProvider>
      ))
      rowOf(container).dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      }))
      await waitFor(() => expect(screen.queryByTestId('message-menu-expand')).toBeTruthy())
      fireEvent.click(screen.getByTestId('message-menu-expand'))
      expect(written).toEqual([MESSAGE_UI_KEY.AGENT_PROMPT])
    })

    // The pending row draws what its call asks and prints, below the request row. A
    // right-click or a long-press there opens the actions of the call that it draws.
    it('opens the request row actions on its pending row', async () => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        spanId: 'toolu_write_1',
        content: rawContent(writeToolUse('export const control = true')),
      })
      const { container } = render(() => (
        <PreferencesProvider>
          <MessageContextMenuHostProvider>
            <MessageBubble
              message={msg}
              pending
              host={{
                pendingRowOpen: () => true,
              }}
            />
          </MessageContextMenuHostProvider>
        </PreferencesProvider>
      ))
      rowOf(container).dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      }))
      await waitFor(() => expect(screen.queryByTestId('message-context-menu')?.querySelector('[data-testid]')).toBeTruthy())
      const ids = [
        ...screen.getByTestId('message-context-menu').querySelectorAll('[data-testid]'),
      ]
        .map(el => el.getAttribute('data-testid'))
      expect(ids).toContain('message-menu-copy-json')
      expect(ids).toContain('message-menu-diff-view')
    })

    // Only a drawn tool row reports what it clips, and the pending row draws no header.
    // Its menu therefore offers no Expand, although the request row's menu does.
    it('offers no Expand on the pending row of a request row that offers one', async () => {
      const msg = makeMsg({
        source: MessageSource.AGENT,
        spanId: 'toolu_task_1',
        content: rawContent({
          type: 'assistant',
          message: {
            content: [
              {
                type: 'tool_use',
                id: 'toolu_task_1',
                name: 'Task',
                input: { description: 'Fix the build', prompt: 'Run the tests.', subagent_type: 'general-purpose' },
              },
            ],
          },
        }),
      })
      const openMenu = async (pending: boolean) => {
        const { container, unmount } = render(() => (
          <PreferencesProvider>
            <MessageContextMenuHostProvider>
              <MessageBubble
                message={msg}
                pending={pending}
                host={{
                  pendingRowOpen: () => true,
                }}
              />
            </MessageContextMenuHostProvider>
          </PreferencesProvider>
        ))
        rowOf(container).dispatchEvent(new MouseEvent('contextmenu', {
          clientX: 150,
          buttons: 0,
          bubbles: true,
          cancelable: true,
        }))
        await waitFor(() => expect(screen.queryByTestId('message-context-menu')?.querySelector('[data-testid]')).toBeTruthy())
        const ids = [
          ...screen.getByTestId('message-context-menu').querySelectorAll('[data-testid]'),
        ].map(el => el.getAttribute('data-testid'))
        unmount()
        return ids
      }
      expect(await openMenu(false)).toContain('message-menu-expand')
      const pendingIds = await openMenu(true)
      expect(pendingIds).toContain('message-menu-copy-json')
      expect(pendingIds).not.toContain('message-menu-expand')
    })

    it('suppresses the native menu on the row', () => {
      const { container } = renderWithHost(agentMsg())

      const e = new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      })
      rowOf(container).dispatchEvent(e)

      expect(e.defaultPrevented).toBe(true)
    })

    it('arms no gesture on a hidden premeasure copy', () => {
      const { container } = renderWithHost(agentMsg(), { premeasureMode: true })

      const e = new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      })
      rowOf(container).dispatchEvent(e)

      expect(e.defaultPrevented).toBe(false)
    })

    it('offers no recovery actions for a message that delivered', async () => {
      const { container } = renderWithHost(agentMsg())

      rowOf(container).dispatchEvent(
        new MouseEvent('contextmenu', {
          clientX: 150,
          buttons: 0,
          bubbles: true,
          cancelable: true,
        }),
      )
      await waitFor(() => expect(screen.queryByTestId('message-menu-copy-json')).toBeInTheDocument())

      expect(screen.queryByTestId('message-menu-retry')).not.toBeInTheDocument()
      expect(screen.queryByTestId('message-menu-delete')).not.toBeInTheDocument()
    })

    it('renders without a host, so a bare bubble is unaffected', () => {
      const { container } = render(() => (
        <PreferencesProvider>
          <MessageBubble message={agentMsg()} selectionDestination={testSelectionDestination()} />
        </PreferencesProvider>
      ))

      const e = new MouseEvent('contextmenu', {
        clientX: 150,
        buttons: 0,
        bubbles: true,
        cancelable: true,
      })
      rowOf(container).dispatchEvent(e)

      expect(e.defaultPrevented).toBe(false)
    })
  })
})

// ---------------------------------------------------------------------------
// Tool row toolbar: the kind's own words, and Quote
// ---------------------------------------------------------------------------

describe('tool row toolbar labels', () => {
  // An empty command output leaves the command as the copyable text. The outer toolbar must
  // display Copy Command.

  it('states the kind\'s own words on the outer toolbar Copy button', () => {
    const msg = makeMsg({
      agentProvider: AgentProvider.CODEX,
      source: MessageSource.AGENT,
      spanId: 'codex-exec',
      content: rawContent({
        item: {
          id: 'codex-exec',
          type: 'commandExecution',
          status: 'completed',
          command: 'ls -la',
          aggregated_output: '',
          exit_code: 0,
        },
      }),
    })

    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination()} />
      </PreferencesProvider>
    ))

    expect(screen.getByRole('button', { name: 'Copy Command', hidden: true })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Copy', hidden: true })).not.toBeInTheDocument()
  })
})

// ---------------------------------------------------------------------------
// Tool row Quote
// ---------------------------------------------------------------------------

describe('tool row quote', () => {
  it('omits composer actions when a message has no writable destination', () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'This message is quotable.' },
          ],
        },
      }),
    })
    render(() => <PreferencesProvider><MessageBubble message={msg} /></PreferencesProvider>)
    expect(screen.getByTestId('message-toolbar')).toBeInTheDocument()
    expect(screen.queryByTestId('message-quote')).toBeNull()
    expect(screen.queryByTestId('message-paste')).toBeNull()
  })

  /** Return the text that Quote supplies after the test renders and clicks one bubble. */
  function quoteOf(msg: ReturnType<typeof makeMsg>): string[] {
    const quoted: string[] = []
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={msg} selectionDestination={testSelectionDestination(text => quoted.push(text))} />
      </PreferencesProvider>
    ))
    fireEvent.click(screen.getByTestId('message-quote'))
    return quoted
  }

  // A running TodoWrite row already supplies a checklist. Offer Copy and Quote before its result
  // arrives.

  it('offers Quote and Copy on a running to-do row', () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(todoWriteToolUse([
        { content: 'Task A', status: 'pending', activeForm: 'Working on A' },
        { content: 'Task B', status: 'completed', activeForm: 'Working on B' },
      ])),
    })

    expect(quoteOf(msg)).toEqual(['> - [ ] Task A\n> - [x] Task B\n\n'])
    expect(screen.getByRole('button', { name: 'Copy', hidden: true })).toBeInTheDocument()
  })

  it('renders and quotes a native tool through its stored Worker span', () => {
    const msg = makeMsg({
      agentProvider: AgentProvider.OPENCODE,
      source: MessageSource.AGENT,
      spanId: 'worker-native-span',
      spanType: 'shell',
      content: rawContent({
        type: 'session.tool.success',
        data: {
          sessionID: 'ses_1',
          assistantMessageID: 'msg_1',
          id: 'native-call',
          name: 'shell',
          input: { command: 'pwd' },
          content: [
            { type: 'text', text: '/native/project' },
          ],
          metadata: { exit: 0 },
        },
      }),
    })
    expect(quoteOf(msg).join('')).toContain('/native/project')
    expect(screen.queryByTestId('unrendered-row')).not.toBeInTheDocument()
  })

  it('quotes a to-do row that carries a result with the saved checklist', () => {
    const msg = makeMsg({
      agentProvider: AgentProvider.GROK_BUILD,
      source: MessageSource.AGENT,
      content: rawContent({
        sessionUpdate: 'plan',
        entries: [
          { content: 'plan one', status: 'pending' },
          { content: 'plan two', status: 'completed' },
        ],
      }),
    })

    expect(quoteOf(msg)).toEqual(['> - [ ] plan one\n> - [x] plan two\n\n'])
  })

  it('offers Quote on a grep result row, with the matches as its text', () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      spanId: 'toolu_grep_1',
      spanType: 'Grep',
      content: rawContent({
        type: 'user',
        message: {
          content: [
            { type: 'tool_result', tool_use_id: 'toolu_grep_1', content: 'src/a.ts:1:hit\nsrc/b.ts:2:hit' },
          ],
        },
      }),
    })

    expect(quoteOf(msg)).toEqual(['> src/a.ts:1:hit\n> src/b.ts:2:hit\n\n'])
  })

  // The preview supplies file paths. Quote must supply the diff from copyableContent instead.

  // The preview supplies file paths. Quote must supply the diff from copyableContent instead.
  it('quotes a file-change row with the diff rather than the file path', () => {
    const msg = makeMsg({
      source: MessageSource.AGENT,
      content: rawContent(editToolUse('const a = 1', 'const a = 2')),
    })

    const quoted = quoteOf(msg)
    expect(quoted).toHaveLength(1)
    expect(quoted[0]).toContain('> -const a = 1')
    expect(quoted[0]).toContain('> +const a = 2')
    expect(quoted[0]).not.toBe('> /src/app.ts\n\n')
  })
})

// A hidden premeasure copy measures a tool row before the reader reaches it. The row
// in the list draws the other half of its tool call, so a copy that measured without
// it reported a height that the row changed in the list.
describe('the request of a tool call in a hidden copy', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  /**
   * A Claude tool RESULT with the span id `spanId`. A result row states neither the tool
   * name nor the arguments, so it waits for its request.
   */
  function toolResult(spanId: string, seq = 2n): AgentChatMessage {
    return makeMsg({
      id: `result-${spanId}`,
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.USER,
      seq,
      spanId,
      spanType: 'Read',
      content: rawContent({
        type: 'user',
        message: {
          content: [
            { type: 'tool_result', tool_use_id: spanId, content: 'notes' },
          ],
        },
      }),
    })
  }

  /** A Claude tool REQUEST with the span id `spanId`. */
  function toolRequest(spanId: string, seq = 1n): AgentChatMessage {
    return makeMsg({
      id: `request-${spanId}`,
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      seq,
      spanId,
      spanType: 'Read',
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            {
              type: 'tool_use',
              id: spanId,
              name: 'Read',
              input: { file_path: 'notes.txt' },
            },
          ],
        },
      }),
    })
  }

  /**
   * Mount a bubble with a readiness scope, as a row copy gives it, over a resolver whose
   * fetch of the request the test controls. `premeasureMode` is the hidden copy, and
   * the row in the list otherwise.
   */
  function mountCopy(initial: AgentChatMessage, loadRequest: MessageContextResolver['loadRequest'], premeasureMode = true) {
    const [message, setMessage] = createSignal(initial)
    const resolver: MessageContextResolver = {
      ...testMessageContext({
        messages: () => [
          message(),
        ],
      }),
      loadRequest,
    }
    let scope!: RenderReadinessScope
    render(() => {
      scope = createRenderReadinessScope()
      return (
        <PreferencesProvider>
          <MessageBubble
            message={message()}
            host={{ messages: resolver }}
            premeasureMode={premeasureMode}
            readiness={scope}
          />
        </PreferencesProvider>
      )
    })
    return { scope, setMessage }
  }

  it('holds the copy until the lookup settles', async () => {
    const lookup = deferred<void>()
    const loadRequest = vi.fn(() => lookup.promise)
    const { scope } = mountCopy(toolResult('toolu_a'), loadRequest)

    await waitFor(() => expect(loadRequest).toHaveBeenCalledOnce())
    expect(scope.measurable()).toBe(false)

    lookup.resolve()
    await waitFor(() => expect(scope.measurable()).toBe(true))
  })

  /**
   * Mount the copy of the request row `request` with the expand state `expanded`, over a
   * resolver whose lookup of the result the test controls.
   */
  function mountRequestCopy(request: AgentChatMessage, expanded: boolean | (() => boolean), loadResult: MessageContextResolver['loadResult'], premeasureMode = true) {
    const readExpanded = typeof expanded === 'function'
      ? expanded
      : () => expanded
    const resolver: MessageContextResolver = {
      ...testMessageContext({
        messages: () => [
          request,
        ],
      }),
      loadResult,
    }
    let scope!: RenderReadinessScope
    render(() => {
      scope = createRenderReadinessScope()
      return (
        <PreferencesProvider>
          <MessageBubble
            message={request}
            host={{
              messages: resolver,
              getMessageUiState: key => key === MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED
                ? readExpanded()
                : undefined,
            }}
            premeasureMode={premeasureMode}
            readiness={scope}
          />
        </PreferencesProvider>
      )
    })
    return scope
  }

  // An expanded request row heads itself with the words of the newest call of its span, so
  // its copy waits for the lookup of the result as it waits for the request.
  it('holds the copy of an expanded request row until the lookup of its result settles', async () => {
    const lookup = deferred<void>()
    const loadResult = vi.fn(() => lookup.promise)
    const scope = mountRequestCopy(toolRequest('toolu_b'), true, loadResult)

    await waitFor(() => expect(loadResult).toHaveBeenCalledOnce())
    expect(loadResult).toHaveBeenCalledWith({ spanId: 'toolu_b', agentSessionId: '' })
    expect(scope.measurable()).toBe(false)

    lookup.resolve()
    await waitFor(() => expect(scope.measurable()).toBe(true))
  })

  it('keeps an established request visible while expanding fetches its result', async () => {
    const lookup = deferred<void>()
    const loadResult = vi.fn(() => lookup.promise)
    const [expanded, setExpanded] = createSignal(false)
    // oxlint-disable-next-line solid/reactivity -- The helper reads this accessor in the mounted bubble.
    const scope = mountRequestCopy(toolRequest('toolu_b'), () => expanded(), loadResult, false)
    expect(scope.measurable()).toBe(true)

    setExpanded(true)
    await waitFor(() => expect(loadResult).toHaveBeenCalledOnce())
    expect(scope.measurable()).toBe(false)
    expect(scope.pending()).toBe(false)
    expect(scope.replacing()).toBe(true)

    lookup.resolve()
    await waitFor(() => expect(scope.measurable()).toBe(true))
  })

  it('looks no result up, and holds nothing, for a collapsed request row', async () => {
    const loadResult = vi.fn(() => undefined)
    const scope = mountRequestCopy(toolRequest('toolu_b'), false, loadResult)
    await settleWorkerReplies()

    expect(loadResult).not.toHaveBeenCalled()
    expect(scope.measurable()).toBe(true)
  })

  it('looks no result up for a result row, whose header is its own', async () => {
    const loadResult = vi.fn(() => undefined)
    const scope = mountRequestCopy(toolResult('toolu_a'), true, loadResult)
    await settleWorkerReplies()

    expect(loadResult).not.toHaveBeenCalled()
    expect(scope.measurable()).toBe(true)
  })

  it('releases the copy when the lookup fails', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const lookup = deferred<void>()
      const loadRequest = vi.fn(() => lookup.promise)
      const { scope } = mountCopy(toolResult('toolu_a'), loadRequest)
      await waitFor(() => expect(scope.measurable()).toBe(false))

      lookup.reject(new Error('the worker is unavailable'))

      // The copy then reports the height that it has.
      await waitFor(() => expect(scope.measurable()).toBe(true))
    }
    finally {
      warn.mockRestore()
    }
  })

  it('looks nothing up, and holds nothing, for a row that is no tool row', async () => {
    const loadRequest = vi.fn(() => undefined)
    const text = makeMsg({
      agentProvider: AgentProvider.CLAUDE_CODE,
      source: MessageSource.AGENT,
      seq: 1n,
      content: rawContent({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'Done.' },
          ],
        },
      }),
    })
    const { scope } = mountCopy(text, loadRequest)
    await settleWorkerReplies()

    expect(loadRequest).not.toHaveBeenCalled()
    expect(scope.measurable()).toBe(true)
  })

  it('releases the copy at the limit when the request does not arrive', async () => {
    vi.useFakeTimers()
    const loadRequest = vi.fn(() => new Promise<void>(() => {}))
    const { scope } = mountCopy(toolResult('toolu_a'), loadRequest)
    await vi.advanceTimersByTimeAsync(0)
    expect(scope.measurable()).toBe(false)

    await expectReleasedAtRequestLimit(scope)
    // The limit ends only the wait of the copy: it starts no second lookup.
    expect(loadRequest).toHaveBeenCalledOnce()
  })

  it('stays released when the request arrives before the limit', async () => {
    vi.useFakeTimers()
    const lookup = deferred<void>()
    const { scope } = mountCopy(toolResult('toolu_a'), () => lookup.promise)
    await vi.advanceTimersByTimeAsync(0)
    expect(scope.measurable()).toBe(false)

    lookup.resolve()
    await vi.advanceTimersByTimeAsync(0)
    expect(scope.measurable()).toBe(true)

    await vi.advanceTimersByTimeAsync(READINESS_REQUEST_LIMIT_MS + 1)
    expect(scope.measurable()).toBe(true)
  })

  it('starts the limit again for a new message of the same bubble', async () => {
    vi.useFakeTimers()
    const loadRequest = vi.fn(() => new Promise<void>(() => {}))
    const { scope, setMessage } = mountCopy(toolResult('toolu_a'), loadRequest)
    await vi.advanceTimersByTimeAsync(4000)

    setMessage(toolResult('toolu_b', 3n))
    await vi.advanceTimersByTimeAsync(0)
    expect(loadRequest).toHaveBeenCalledTimes(2)

    // The rest of the limit of the first message. Its timer is cleared, so the copy
    // still waits for the lookup of the second message.
    await vi.advanceTimersByTimeAsync(READINESS_REQUEST_LIMIT_MS - 4000)
    expect(scope.measurable()).toBe(false)

    await vi.advanceTimersByTimeAsync(4000)
    expect(scope.measurable()).toBe(true)
  })

  it.each([
    ['the hidden copy', true],
    ['the row in the list', false],
  ] as const)('holds nothing for %s when the lookup needs no request', async (_copy, premeasureMode) => {
    // The resolver answers at once that the browser holds the request.
    const loadRequest = vi.fn(() => undefined)
    const { scope } = mountCopy(toolResult('toolu_a'), loadRequest, premeasureMode)

    await waitFor(() => expect(loadRequest).toHaveBeenCalledOnce())
    // A wait would hide the row at each mount, and hold its first height read.
    expect(scope.measurable()).toBe(true)
  })

  it('holds the row in the list until a request for its request settles', async () => {
    // A row that a stored height admitted had no hidden copy, so its request can be
    // missing at its mount. The row must not show before the request arrived.
    const lookup = deferred<void>()
    const loadRequest = vi.fn(() => lookup.promise)
    const { scope } = mountCopy(toolResult('toolu_a'), loadRequest, false)

    await waitFor(() => expect(loadRequest).toHaveBeenCalledOnce())
    expect(scope.measurable()).toBe(false)

    lookup.resolve()
    await waitFor(() => expect(scope.measurable()).toBe(true))
  })

  it('releases the row in the list at the limit when the request does not arrive', async () => {
    vi.useFakeTimers()
    const loadRequest = vi.fn(() => new Promise<void>(() => {}))
    const { scope } = mountCopy(toolResult('toolu_a'), loadRequest, false)
    await vi.advanceTimersByTimeAsync(0)
    expect(scope.measurable()).toBe(false)

    await expectReleasedAtRequestLimit(scope)
  })

  it('starts a new limit when a new message of the same span joins a running lookup', async () => {
    vi.useFakeTimers()
    // The resolver gives every message of a span the one request that runs.
    const running = new Promise<void>(() => {})
    const loadRequest = vi.fn(() => running)
    const { scope, setMessage } = mountCopy(toolResult('toolu_a'), loadRequest)
    await vi.advanceTimersByTimeAsync(6000)

    setMessage(toolResult('toolu_a', 3n))
    await vi.advanceTimersByTimeAsync(4000)
    expect(loadRequest).toHaveBeenCalledTimes(2)

    // 10 s after the first message: its limit ended with its wait, so the copy still waits.
    expect(scope.measurable()).toBe(false)

    await expectReleasedAtRequestLimit(scope, 4000)
  })

  it('ends the wait when a new message of the bubble needs no request', async () => {
    const pending = new Promise<void>(() => {})
    const loadRequest = vi.fn<MessageContextResolver['loadRequest']>(message => (message.seq === 2n
      ? pending
      : undefined))
    const { scope, setMessage } = mountCopy(toolResult('toolu_a'), loadRequest)
    await waitFor(() => expect(scope.measurable()).toBe(false))

    setMessage(toolResult('toolu_b', 3n))

    await waitFor(() => expect(loadRequest).toHaveBeenCalledTimes(2))
    expect(scope.measurable()).toBe(true)
  })

  // No row reads a later message of its span, so a request row asks for nothing and
  // waits for nothing, also when its result is missing from the browser.
  it('holds nothing for a request row, whose result it never reads', async () => {
    const request = toolRequest('toolu_a')
    const resolver = testMessageContext({
      messages: () => [request],
    })
    let scope!: RenderReadinessScope
    render(() => {
      scope = createRenderReadinessScope()
      return (
        <PreferencesProvider>
          <MessageBubble message={request} host={{ messages: resolver }} premeasureMode readiness={scope} />
        </PreferencesProvider>
      )
    })
    await settleWorkerReplies()
    expect(resolver.loadRequest(request)).toBeUndefined()
    expect(scope.measurable()).toBe(true)
  })
})

// A request row never reads its result, but its one-line HEADER states the newest call
// of its span that the browser holds: the result row's call once the result landed. The
// header is one line while the row is collapsed, so this changes its words and never the
// height of the row.
describe('the header of a request row', () => {
  const request = makeMsg({
    id: 'plan-request',
    agentProvider: AgentProvider.CLAUDE_CODE,
    source: MessageSource.AGENT,
    seq: 1n,
    spanId: 'toolu_plan',
    spanType: 'ExitPlanMode',
    content: rawContent({
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'toolu_plan',
            name: 'ExitPlanMode',
            input: {},
          },
        ],
      },
    }),
  })
  const result = makeMsg({
    id: 'plan-result',
    agentProvider: AgentProvider.CLAUDE_CODE,
    source: MessageSource.USER,
    seq: 2n,
    spanId: 'toolu_plan',
    spanType: 'ExitPlanMode',
    content: rawContent({
      type: 'user',
      message: {
        content: [
          { type: 'tool_result', tool_use_id: 'toolu_plan', content: 'ok' },
        ],
      },
      tool_use_result: { filePath: '/repo/.plans/one.md' },
    }),
  })

  it('states the newest call of its span once the browser holds the result', async () => {
    const [messages, setMessages] = createSignal<AgentChatMessage[]>([request])
    const resolver = testMessageContext({ messages })
    render(() => (
      <PreferencesProvider>
        <MessageBubble message={request} host={{ messages: resolver }} />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()
    const content = screen.getByTestId('message-content')
    expect(content).toHaveTextContent('Exit plan mode')

    setMessages([request, result])
    await settleWorkerReplies()
    expect(content).toHaveTextContent('Plan approved')
    // The plan file is a fact of the result, which only the result row draws.
    expect(content).not.toHaveTextContent('/repo/.plans/one.md')
  })
})

// A row reads its file image only near the view. The host states whether the row is near
// the view, and it runs that test again when the answer can differ (see
// MessageBubbleHost.rowNearView): with every row measured before it mounts, no height
// change does.
describe('a file image in a row that comes near the view', () => {
  /** A Codex row that views the image file `/repo/shot.png`, and a resolver that counts its reads. */
  function viewedImageRow() {
    const viewed = makeMsg({
      id: 'view-row',
      agentProvider: AgentProvider.CODEX,
      source: MessageSource.AGENT,
      seq: 1n,
      spanId: 'view-1',
      content: rawContent({
        item: {
          type: 'imageView',
          id: 'view-1',
          path: '/repo/shot.png',
          status: 'completed',
        },
        threadId: 't1',
      }),
    })
    const fetchFileImage = vi.fn(async () => ({
      mimeType: 'image/png',
      data: pngBase64(12, 8),
    }))
    const resolver = testMessageContext({
      messages: () => [viewed],
      fetchFileImage,
      fetchFileImageSize: async () => ({ width: 12, height: 8 }),
    })
    return { viewed, resolver, fetchFileImage }
  }

  it('reads the image when the host reports the row near the view', async () => {
    const { viewed, resolver, fetchFileImage } = viewedImageRow()
    const [nearView, setNearView] = createSignal(false)
    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble
          message={viewed}
          host={{
            messages: resolver,
            rowNearView: nearView,
          }}
        />
      </PreferencesProvider>
    ))
    await settleWorkerReplies()
    expect(fetchFileImage).not.toHaveBeenCalled()

    // The row comes near the view: the end of a scroll, or a pane that grew taller.
    setNearView(true)

    await waitFor(() => expect(fetchFileImage).toHaveBeenCalledOnce())
    await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
  })

  it('reads the image at once for a host that states no near view', async () => {
    const { viewed, resolver, fetchFileImage } = viewedImageRow()
    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble message={viewed} host={{ messages: resolver }} />
      </PreferencesProvider>
    ))

    await waitFor(() => expect(fetchFileImage).toHaveBeenCalledOnce())
    await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
  })
})

// A tab draws its saved rows before the agent's settings reach the browser, so the label of
// the mode that a plan approval switched to arrives after the row draws. The row is the real
// transcript's: the entry cache, and the render cache under the row's render key.
describe('MessageBubble saved plan approval', () => {
  afterEach(() => clearSettingsLabelCache())

  const PLAN_PROMPT = create(ControlPromptSchema, {
    kind: { case: 'plan', value: {} },
  })

  function approval(permissionMode: string) {
    return create(ControlDecisionSchema, {
      kind: {
        case: 'plan',
        value: { approve: true, permissionMode },
      },
    })
  }

  it.each([
    {
      provider: AgentProvider.DEVIN,
      mode: 'auto-medium',
      label: 'Auto (Medium)',
      groups: [
        create(AvailableOptionGroupSchema, {
          id: OPTION_ID_PERMISSION_MODE,
          options: [
            { id: 'auto-high', name: 'Auto (High)' },
            { id: 'auto-medium', name: 'Auto (Medium)' },
          ],
        }),
      ],
    },
    {
      // Copilot's catalog holds its session mode beside its permission mode.
      provider: AgentProvider.GITHUB_COPILOT,
      mode: COPILOT_PERMISSION_MODE.Assisted,
      label: 'Assisted',
      groups: [
        create(AvailableOptionGroupSchema, {
          id: COPILOT_OPTION.SessionMode,
          options: [
            { id: COPILOT_MODE.Interactive, name: 'Interactive' },
            { id: COPILOT_MODE.Plan, name: 'Plan' },
          ],
        }),
        create(AvailableOptionGroupSchema, {
          id: OPTION_ID_PERMISSION_MODE,
          options: [
            { id: COPILOT_PERMISSION_MODE.Manual, name: 'Manual' },
            { id: COPILOT_PERMISSION_MODE.Assisted, name: 'Assisted' },
          ],
        }),
      ],
    },
  ])('draws the label of the mode that arrives after the row: $label', ({ provider, mode, label, groups }) => {
    const message = makeControlResponseMessage(provider, { approved: true }, undefined, {
      prompt: PLAN_PROMPT,
      decision: approval(mode),
    })
    const scenario = createTranscriptScenario({
      archive: [message],
    })
    const view = scenario.renderBubble(message.id)
    expect(view.getByTestId('control-response-text')).toHaveTextContent(`Approve (${mode})`)

    updateSettingsLabelCache(provider, groups)
    expect(view.getByTestId('control-response-text')).toHaveTextContent(`Approve (${label})`)
  })
})

describe('MessageBubble Antigravity task_notification command output', () => {
  it('renders command output inside a notification bubble with Expand and Copy toolbar actions', async () => {
    const longOutput = Array.from({ length: 20 }, (_, i) => ` ✓ |node| test-${i + 1}.test.ts`).join('\r\n')
    const message = makeMsg({
      id: 'ag-task-notif-1',
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.ANTIGRAVITY_CLI,
      content: rawContent({
        type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
        status: 'CORTEX_STEP_STATUS_DONE',
        systemMessage: {
          eventType: 'task_notification',
          agentMessage: {
            content: `Task id "c/task-1" finished with result:\nCommand exited with code 0.\n\nCommand output:\n${longOutput}`,
            sender: 'c/task-1',
          },
          renderInfo: {
            title: 'Run Vitest finished',
            contentBlocks: [
              {
                terminal: {
                  command: 'bunx vitest run',
                  cwd: '/repo/frontend',
                  exitCode: 0,
                  output: longOutput,
                },
              },
            ],
          },
        },
      }),
    })
    const [expanded, setExpanded] = createSignal(false)
    const { container } = render(() => (
      <PreferencesProvider>
        <MessageBubble
          message={message}
          workingDir="/repo"
          host={{
            getMessageUiState: key => key === MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED
              ? expanded()
              : undefined,
            setMessageUiState: (key, value) => {
              if (key === MESSAGE_UI_KEY.TOOL_RESULT_EXPANDED)
                setExpanded(value)
            },
          }}
        />
      </PreferencesProvider>
    ))
    const bubble = container.querySelector('[data-testid="message-bubble"]')
    expect(bubble?.getAttribute('data-category')).toBe('notification')
    expect(container.querySelector('[data-testid="command-notification"]')).not.toBeNull()
    expect(container.textContent).toContain('Run Vitest finished')
    expect(container.textContent).toContain('bunx vitest run')
    expect(container.textContent).toContain('Working directory:')
    expect(container.textContent).toContain('frontend')
    expect(container.querySelector('table')).toBeNull()

    const expandButton = container.querySelector('button[aria-label="Expand"]')
    expect(expandButton).not.toBeNull()
    expect(container.querySelector('[data-tool-output-preview]')?.textContent).not.toContain('test-20.test.ts')
    fireEvent.click(expandButton!)
    expect(container.querySelector('[data-tool-output-preview]')?.textContent).toContain('test-20.test.ts')

    const copyButton = container.querySelector('button[aria-label="Copy"]')
    expect(copyButton).not.toBeNull()
    fireEvent.click(copyButton!)
    await waitFor(() => expect(clipboardContent).toBe(longOutput))
  })

  it('quotes command output when selectionDestination is set and omits Copy when output is empty', () => {
    const insert = vi.fn()
    const withOutput = makeMsg({
      id: 'ag-task-notif-quote',
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.ANTIGRAVITY_CLI,
      content: rawContent({
        type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
        systemMessage: {
          eventType: 'task_notification',
          renderInfo: {
            title: 'Done',
            contentBlocks: [
              {
                terminal: { command: 'echo hi', output: 'hi\n', exitCode: 0 },
              },
            ],
          },
        },
      }),
    })
    const quotedView = render(() => (
      <PreferencesProvider>
        <MessageBubble
          message={withOutput}
          selectionDestination={testSelectionDestination(insert)}
        />
      </PreferencesProvider>
    ))
    const quoteButton = quotedView.container.querySelector('[data-testid="message-quote"]')
    expect(quoteButton).not.toBeNull()
    fireEvent.click(quoteButton!)
    expect(insert).toHaveBeenCalledWith('> hi\n> \n\n')

    const emptyOutput = makeMsg({
      id: 'ag-task-notif-empty',
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.ANTIGRAVITY_CLI,
      content: rawContent({
        type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
        systemMessage: {
          eventType: 'task_notification',
          renderInfo: {
            title: 'Silent',
            contentBlocks: [
              {
                terminal: { command: 'true', output: '', exitCode: 0 },
              },
            ],
          },
        },
      }),
    })
    const emptyView = render(() => (
      <PreferencesProvider>
        <MessageBubble message={emptyOutput} />
      </PreferencesProvider>
    ))
    expect(emptyView.container.querySelector('button[aria-label="Copy"]')).toBeNull()
    expect(emptyView.container.textContent).toContain('[no output]')
  })
})
