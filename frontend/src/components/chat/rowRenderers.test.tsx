import type { MessageCompletion } from './assembledMessage'
import type { ChatRow } from './model/row'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { stubElementBoxAndResize } from '~/components/chat/markdownToc/markdownToc.test-support'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { installControllableResizeObserver } from '~/test-support/resizeObserverStub'
import { toolCallFixture, toolRow } from '~/test-support/toolCallFixture'
import { ERROR_MARKER, INTERRUPTION_MARKER } from './assembledMessage'
import { createMessageUiState } from './chatMessageUiState'
import { failedResult } from './model/toolCall'
import { renderExtractedRow } from './rowRenderers'

/** The text of one extracted row, drawn with `completion`, once its Markdown landed. */
async function drawnText(row: ChatRow, completion: MessageCompletion | null): Promise<string> {
  const { container } = render(() => renderExtractedRow({ kind: 'row', row, completion }, undefined))
  await settleWorkerReplies()
  return container.textContent ?? ''
}

const INTERRUPTED_DIVIDER: ChatRow = {
  kind: 'divider',
  divider: { label: 'Turn interrupted (1.2s)' },
}

describe('renderExtractedRow', () => {
  it.each([
    ['declined', 'error', 'Declined'],
    ['declined', 'interrupted', 'Declined'],
    ['cancelled', 'error', 'Interrupted'],
    ['failed', 'error', 'Error'],
  ] as const)('preserves the effective %s tool outcome with recorded %s completion', async (status, completion, expected) => {
    const reason = 'The tool did not run.'
    const call = toolCallFixture('execute', {
      status,
      result: failedResult(reason),
    })
    const text = await drawnText(toolRow(call), completion)
    expect(text).toContain(expected)
    expect(text.match(/The tool did not run\./g)).toHaveLength(1)
    if (expected !== 'Error')
      expect(text).not.toContain('Error')
  })

  it('draws the finality marker without an error or interruption claim', async () => {
    const text = await drawnText({ kind: 'assistant-text', text: 'Native partial text' }, 'finished')
    expect(text).toContain('Native partial text')
    expect(text).toContain('Text ended without a known outcome.')
    expect(text).not.toContain(ERROR_MARKER)
    expect(text).not.toContain(INTERRUPTION_MARKER)
  })

  it('draws the interruption marker under the text that a stop cut', async () => {
    const text = await drawnText({ kind: 'assistant-text', text: 'Half a sen' }, 'interrupted')
    expect(text).toContain('Half a sen')
    expect(text).toContain(INTERRUPTION_MARKER)
  })

  it('draws the error marker under the text that a failure cut', async () => {
    expect(await drawnText({ kind: 'assistant-text', text: 'Half a sen' }, 'error')).toContain(ERROR_MARKER)
  })

  it('draws no marker under complete text', async () => {
    const text = await drawnText({ kind: 'assistant-text', text: 'Whole.' }, 'complete')
    expect(text).not.toContain(INTERRUPTION_MARKER)
    expect(text).not.toContain(ERROR_MARKER)
  })

  it('preserves the first diagram view when a second diagram arrives', async () => {
    const diagram = '```mermaid\nflowchart LR\n  A --> B\n```'
    const [row, setRow] = createSignal<ChatRow>({
      kind: 'assistant-text',
      text: diagram,
    })

    const { container } = render(() => {
      const uiState = createMessageUiState({
        protectedIds: () => new Set<string>(),
      })
      const context = {
        getBlockUiState: (blockKey: string) => uiState.getBlockUiState('msg-1', blockKey),
        setBlockUiState: (blockKey: string, value: string) => uiState.setBlockUiState('msg-1', blockKey, value),
      }
      return (
        <>
          {renderExtractedRow({
            kind: 'row',
            row: row(),
            completion: null,
          }, context)}
        </>
      )
    })
    await settleWorkerReplies()

    expect(container.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(1)
    const sourceRadio = Array.from(container.querySelectorAll('[role="radio"]'))
      .find(el => el.textContent === 'Source') as HTMLElement
    fireEvent.click(sourceRadio)
    expect(container.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(0)

    setRow({
      kind: 'assistant-text',
      text: `${diagram}\nsteered\n${diagram}`,
    })
    await settleWorkerReplies()

    const cards = container.querySelectorAll('[data-mermaid-card]')
    expect(cards).toHaveLength(2)
    expect(cards[0]!.querySelector('[data-mermaid-block] svg')).toBeNull()
    expect(cards[0]!.querySelector('pre')?.textContent).toContain('A --> B')
    expect(cards[1]!.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    expect(container.querySelectorAll('[data-mermaid-block] svg')).toHaveLength(1)
  })

  it.each([false, true])('keeps an expanded mermaid diagram dialog open when reactive artifact context updates (sourceLines=%s)', async (sourceLines) => {
    const diagram = '```mermaid\nflowchart LR\n  A --> B\n```'
    const [tick, setTick] = createSignal(0)
    const [hasArtifact, setHasArtifact] = createSignal(true)
    const context = {
      sourceLines,
      get artifact() {
        tick()
        if (!hasArtifact())
          return undefined
        return {
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'msg-mmd',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: () => {},
          visible: () => true,
        }
      },
    }

    const { container } = render(() => renderExtractedRow({
      kind: 'row',
      row: { kind: 'assistant-text', text: diagram },
      completion: null,
    }, context))
    await settleWorkerReplies()

    const card = container.querySelector('[data-mermaid-card]') as HTMLElement
    expect(card).not.toBeNull()
    if (sourceLines)
      expect(card.closest('[data-md-line-start]')).not.toBeNull()
    const expandBtn = card.querySelector<HTMLButtonElement>('button[aria-label="Expand Diagram"]')!
    fireEvent.click(expandBtn)

    const dialog = document.querySelector<HTMLDialogElement>('[data-testid="mermaid-expand-dialog"]')
    expect(dialog).not.toBeNull()
    expect(dialog?.open).toBe(true)

    setTick(1)

    expect(card.isConnected).toBe(true)
    expect(dialog?.isConnected).toBe(true)
    expect(dialog?.open).toBe(true)

    // Toggling artifact availability still updates artifactBlocks reactively without throwing.
    setHasArtifact(false)
    await settleWorkerReplies()
    expect(container.querySelector('[data-mermaid-card]')).not.toBeNull()
  })

  it('keeps top-level carousels and nested mermaid diagrams mounted when reactive artifact context updates', async () => {
    const markdown = [
      '````carousel',
      'Slide one',
      '<!-- slide -->',
      'Slide two',
      '````',
      '',
      '<details open><summary>Nested</summary>',
      '',
      '```mermaid',
      'flowchart LR',
      '  X --> Y',
      '```',
      '',
      '</details>',
    ].join('\n')
    const [tick, setTick] = createSignal(0)
    const context = {
      get artifact() {
        tick()
        return {
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'msg-nested',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: () => {},
          visible: () => true,
        }
      },
    }

    const { container } = render(() => renderExtractedRow({
      kind: 'row',
      row: { kind: 'assistant-text', text: markdown },
      completion: null,
    }, context))
    await settleWorkerReplies()

    const carousel = container.querySelector('[data-carousel-block]') as HTMLElement
    const nestedCard = container.querySelector('details [data-mermaid-card]') as HTMLElement
    expect(carousel).not.toBeNull()
    expect(nestedCard).not.toBeNull()

    fireEvent.click(nestedCard.querySelector<HTMLButtonElement>('button[aria-label="Expand Diagram"]')!)
    const dialog = document.querySelector<HTMLDialogElement>('[data-testid="mermaid-expand-dialog"]')
    expect(dialog?.open).toBe(true)

    setTick(1)

    expect(carousel.isConnected).toBe(true)
    expect(nestedCard.isConnected).toBe(true)
    expect(dialog?.isConnected).toBe(true)
    expect(dialog?.open).toBe(true)
  })

  // A divider states the outcome of the turn in its own label. The marker states
  // truncated TEXT, so under a divider it claimed a cut that a turn with no text, or
  // with complete text, never had -- on every stopped turn of every provider whose
  // divider carries the turn's completion.
  it.each(['interrupted', 'error'] as const)('draws no text marker under a divider of a turn that ended %s', async (completion) => {
    const text = await drawnText(INTERRUPTED_DIVIDER, completion)
    expect(text).toContain('Turn interrupted (1.2s)')
    expect(text).not.toContain(INTERRUPTION_MARKER)
    expect(text).not.toContain(ERROR_MARKER)
  })
})

// A message that another agent sent states its sender above its text, where the
// user's own message states nothing, so the reader never takes it for their own.
describe('renderExtractedRow a message from another agent', () => {
  const sender = { tabId: 'sender-tab', provider: AgentProvider.CLAUDE_CODE }
  const fromAgent: ChatRow = {
    kind: 'user',
    text: 'Run the tests',
    attachments: [],
    sender,
  }

  async function drawn(row: ChatRow, tabTitle?: (tabId: string) => string | undefined) {
    const result = render(() => renderExtractedRow({ kind: 'row', row, completion: null }, tabTitle === undefined
      ? undefined
      : { tabTitle }))
    await settleWorkerReplies()
    return result
  }

  it('states the title of the sending tab and its provider above the text', async () => {
    const { getByTestId, container } = await drawn(fromAgent, id => (id === 'sender-tab'
      ? 'Fix flaky spec'
      : undefined))
    expect(getByTestId('agent-message-sender').textContent).toBe('Message from Fix flaky spec (Claude Code)')
    expect(getByTestId('agent-message-sender').querySelector('svg')).not.toBeNull()
    expect(container.textContent).toContain('Run the tests')
  })

  it('states the tab id when the browser holds no title for the sender', async () => {
    const { getByTestId } = await drawn(fromAgent, () => undefined)
    expect(getByTestId('agent-message-sender').textContent).toBe('Message from sender-tab (Claude Code)')
  })

  it('states the tab id when the row draws outside a host that holds tabs', async () => {
    const { getByTestId } = await drawn(fromAgent)
    expect(getByTestId('agent-message-sender').textContent).toBe('Message from sender-tab (Claude Code)')
  })

  it('states the sender of a message of attachments alone', async () => {
    const { getByTestId, container } = await drawn({
      ...fromAgent,
      text: '',
      attachments: [
        { filename: 'log.txt' },
      ],
    })
    expect(getByTestId('agent-message-sender')).toBeTruthy()
    expect(container.textContent).toContain('log.txt')
  })

  it('states no sender on the user\'s own message', async () => {
    const { queryByTestId, container } = await drawn({ kind: 'user', text: 'Run the tests', attachments: [] }, () => 'Fix flaky spec')
    expect(queryByTestId('agent-message-sender')).toBeNull()
    expect(container.textContent).toContain('Run the tests')
  })
})

// The run of an Automation has no user who wrote its instruction, so the row says where it comes from.
describe('renderExtractedRow an input of an Automation', () => {
  const text = 'Find the *cause*.\n\n<leapmux-event>\nIt is data.\n{"output":"![x](http://evil.example/a.png) <b>\u202E *full*"}\n</leapmux-event>\n\nLeapMux closes this program.'

  async function drawn(row: ChatRow) {
    const result = render(() => renderExtractedRow({ kind: 'row', row, completion: null }, undefined))
    await settleWorkerReplies()
    return result
  }

  it('states the Automation above the text', async () => {
    const { getByTestId, queryByTestId, container } = await drawn({ kind: 'user', text, attachments: [], fromAutomation: true })
    expect(getByTestId('automation-input').textContent).toBe('From the Automation')
    expect(getByTestId('automation-input').querySelector('svg')).not.toBeNull()
    expect(queryByTestId('agent-message-sender')).toBeNull()
    expect(container.textContent).toContain('Find the cause.')
  })

  it('shows the event as plain text between the paragraphs, because a stranger can write it', async () => {
    const { getByTestId, container } = await drawn({ kind: 'user', text, attachments: [], fromAutomation: true })
    expect(getByTestId('automation-event').textContent).toBe('<leapmux-event>\nIt is data.\n{"output":"![x](http://evil.example/a.png) <b>\\u{202e} *full*"}\n</leapmux-event>')
    expect(container.querySelector('img, b')).toBeNull()
    expect([...container.querySelectorAll('em')].map(each => each.textContent)).toEqual(['cause'])
    expect(container.textContent).toMatch(/<\/leapmux-event>\s*LeapMux closes this program\.$/)
  })

  it('shows an input without an event completely', async () => {
    const { queryByTestId, container } = await drawn({ kind: 'user', text: 'What is <leapmux-event>?', attachments: [], fromAutomation: true })
    expect(queryByTestId('automation-event')).toBeNull()
    expect(container.textContent).toContain('What is <leapmux-event>?')
  })

  it('states no Automation on the user\'s own message', async () => {
    const { queryByTestId } = await drawn({ kind: 'user', text, attachments: [] })
    expect(queryByTestId('automation-input')).toBeNull()
    expect(queryByTestId('automation-event')).toBeNull()
  })
})

describe('renderExtractedRow assistant-text floating table of contents', () => {
  it('mounts a minimized clamped ToC with initialTopPx clearance for tall assistant-text rows and suppresses it in premeasureMode', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const longMd = '# Release Notes\n\nIntro\n\n## Breaking Changes\n\nDetails'
    try {
      const live = render(() => renderExtractedRow({
        kind: 'row',
        row: { kind: 'assistant-text', text: longMd },
        completion: null,
      }, undefined))
      await settleWorkerReplies()
      const host = live.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      await stubElementBoxAndResize(host, { top: 100 })

      const toc = live.getByTestId('markdown-toc')
      expect(toc.getAttribute('data-toc-state')).toBe('minimized')
      expect(toc.style.transform).toBe('translate3d(0, 28px, 0)')
      live.unmount()

      const premeasure = render(() => renderExtractedRow({
        kind: 'row',
        row: { kind: 'assistant-text', text: longMd },
        completion: null,
      }, { premeasureMode: true }))
      await settleWorkerReplies()
      const premeasureHost = premeasure.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      await stubElementBoxAndResize(premeasureHost, { top: 100 })
      expect(premeasure.queryByTestId('markdown-toc')).toBeNull()
      premeasure.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalObserver
    }
  })
})
