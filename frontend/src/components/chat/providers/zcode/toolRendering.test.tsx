import type { ParsedMessageContent } from '~/lib/messageParser'
import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { TRUNCATION_NOTICE } from '~/components/chat/truncationNotice'
import { MESSAGE_METADATA_FIELD, TOOL_OUTCOME } from '~/generated/contracts/worker-vocab'
import { ZCODE_TOOL } from '~/generated/contracts/zcode-protocol'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { renderListedMessageContent, renderMessageContent } from '~/test-support/messageContentRenderer'
import { testMessageSources } from '~/test-support/messageRenderSources'
import { queryAddedDiffLines } from '~/test-support/shadowDomQueries'
import { providerToolMeta } from '~/test-support/toolCallFixture'
import { COLLAPSED_RESULT_ROWS } from '../../results/collapse'
import { toolOutcomeLabel } from '../../results/toolOutcomeLabel'
import { toolInputPath, toolResultCollapsed } from '../../toolStyles.css'
import { providerFor, resolveMessageForRendering } from '../registry'
import { input } from '../testUtils'
import './plugin'
import '~/components/chat/providers'

const provider = () => providerFor(AgentProvider.ZCODE)!
function event(kind: string, fields: Record<string, unknown>) {
  return {
    type: 'tool.updated',
    payload: { kind, toolCallId: 'call', ...fields },
  }
}

// The request row and, while the call runs, the pending row below it, as the list draws them.
function renderRequest(toolName: string, args: Record<string, unknown>) {
  const request = event('scheduled', { toolName, input: args })
  return render(() => renderListedMessageContent(request, { workingDir: '/project', premeasureMode: true }, provider().transcript.classify(input(request)), AgentProvider.ZCODE))
}

it('renders the ZCode plan in the transcript through the shared plan layout', async () => {
  const { container, getByRole } = renderRequest('ExitPlanMode', { plan: '# Welcome plan\n\n- Keep **original bytes**.' })
  await settleWorkerReplies()
  expect(getByRole('heading', { name: 'Welcome plan' })).toBeInTheDocument()
  expect(container.querySelector('li strong')?.textContent).toBe('original bytes')
  expect(container.querySelector('.lucide-plane-takeoff')).not.toBeNull()
})

it('renders a plan preserved from a native control request', async () => {
  const request = {
    id: 'server-1',
    method: 'interaction/requestUserInput',
    params: {
      requestId: 'plan',
      toolName: 'ExitPlanMode',
      schema: { interaction: 'plan_approval' },
      input: { plan: '# Stored plan\n\n- Keep **original bytes**.' },
    },
  }
  const { getByRole, container } = render(() => renderMessageContent(request, { premeasureMode: true }, provider().transcript.classify(input(request)), AgentProvider.ZCODE))
  await settleWorkerReplies()
  expect(getByRole('heading', { name: 'Stored plan' })).toBeInTheDocument()
  expect(container.querySelector('li strong')?.textContent).toBe('original bytes')
  expect(container.querySelector('.lucide-plane-takeoff')).not.toBeNull()
})

function renderResult(toolName: string, args: Record<string, unknown>, result: Record<string, unknown>, expanded = false) {
  const request = input(event('scheduled', { toolName, input: args }))
  const end = event('result', { result })
  const parsed = input(end)
  const category = provider().transcript.classify({ ...parsed, spanType: toolName })
  const view = render(() => renderMessageContent(end, {
    workingDir: '/project',
    spanType: toolName,
    premeasureMode: true,
    getMessageUiState: () => expanded,
    sources: testMessageSources({
      current: () => parsed,
      request: () => request,
    }),
  }, category, AgentProvider.ZCODE))
  return {
    ...view,
    category,
    meta: providerToolMeta(AgentProvider.ZCODE, end, { category, spanType: toolName, request }),
  }
}

describe('zcode tool rendering', () => {
  // A `result` frame with no request beside it and no span type to borrow a name from.
  // It shows what the tool returned and invents no name.
  it('shows an unmatched completion by its content alone', async () => {
    const end = event('result', {
      result: { success: true, content: 'recovered output' },
    })
    const category = provider().transcript.classify(input(end))
    const { container } = render(() => renderMessageContent(end, {
      premeasureMode: true,
      sources: testMessageSources({
        current: () => input(end),
        request: () => undefined,
      }),
    }, category, AgentProvider.ZCODE))
    await settleWorkerReplies()
    expect(container.textContent).toContain('recovered output')
    for (const invented of ['Run command', 'Read file', 'Search'])
      expect(container.textContent).not.toContain(invented)
  })

  it('uses the shared subagent title', () => {
    const { container } = renderRequest('Agent', { description: 'Inspect project structure', subagent_type: 'explore', prompt: 'Read the entry points.' })
    expect(container.textContent).toContain('Inspect project structure (explore)')
  })

  it('renders the subagent report and separates its native usage footer', async () => {
    const report = '**Findings**\n\nThe entry points are present.'
    const content = `${report}\nagentId: agent_child (use SendMessage with to: 'agent_child', summary: '<5-10 word recap>' to continue this agent)\n<usage>subagent_tokens: 123\ntool_uses: 2\nduration_ms: 1500</usage>`
    const { container, meta } = renderResult('Agent', { description: 'Inspect project structure' }, { success: true, content })
    await settleWorkerReplies()
    expect(container.textContent).toContain('Agent "Inspect project structure" completed')
    expect(container.textContent).toContain('Agent ID:agent_child')
    expect(container.querySelector('strong')?.textContent).toBe('Findings')
    expect(container.textContent).not.toContain('use SendMessage')
    expect(meta?.copyableContent()).toBe(report)
  })

  it('resolves streamed arguments from supplemental content without changing the provider request', () => {
    const request = event('scheduled', { toolName: 'Bash', inputOmitted: true, inputRef: 'model_stream' })
    const original = JSON.stringify(request)
    const parsed = {
      ...input(request),
      supplementalContent: event('scheduled', {
        input: { command: 'printf recovered' },
      }),
    }
    const resolved = resolveMessageForRendering(parsed, AgentProvider.ZCODE)
    const { container } = render(() => renderMessageContent(resolved.parentObject, { premeasureMode: true }, provider().transcript.classify(resolved), AgentProvider.ZCODE))
    expect(container.textContent).toContain('printf recovered')
    expect(JSON.stringify(request)).toBe(original)
  })

  it.each([
    event('scheduled', {
      toolCallId: 'another',
      input: { command: 'wrong' },
    }),
    event('result', {
      input: { command: 'wrong' },
    }),
    event('scheduled', {
      input: ['wrong'],
    }),
  ])('rejects a supplemental input with another identity or an invalid shape: %j', (supplementalContent) => {
    const request = event('scheduled', { toolName: 'Bash', inputOmitted: true })
    const resolved = resolveMessageForRendering({
      ...input(request),
      supplementalContent,
    }, AgentProvider.ZCODE)
    expect(resolved.parentObject).toEqual(request)
  })

  it('keeps an explicit provider input when supplemental content also supplies one', () => {
    const request = event('scheduled', {
      toolName: 'Bash',
      input: { command: 'original' },
    })
    const resolved = resolveMessageForRendering({
      ...input(request),
      supplementalContent: event('scheduled', {
        input: { command: 'stale' },
      }),
    }, AgentProvider.ZCODE)
    expect(resolved.parentObject).toEqual(request)
  })

  it('uses the shared read path and line range title', () => {
    const { container } = renderRequest('Read', { file_path: '/project/file.ts', offset: 10, limit: 5 })
    expect(container.querySelector(`.${toolInputPath}`)?.textContent).toBe('file.ts')
    expect(container.textContent).toContain('(Line 10–14)')
  })

  it('uses the shared write line count and edit statistics', async () => {
    const write = renderRequest('Write', { file_path: '/project/file.ts', content: 'first\nsecond\n' })
    await settleWorkerReplies()
    expect(write.container.querySelector(`.${toolInputPath}`)?.textContent).toBe('file.ts')
    expect(write.container.textContent).toContain('(2 lines)')
    const edit = renderRequest('Edit', { file_path: '/project/file.ts', old_string: 'before', new_string: 'after' })
    await settleWorkerReplies()
    expect(edit.container.querySelector(`.${toolInputPath}`)?.textContent).toBe('file.ts')
    expect(edit.container.textContent).toContain('+1')
    expect(edit.container.textContent).toContain('-1')
  })

  it('uses the provider description for a command title', () => {
    const { container } = renderRequest('Bash', { command: 'printf marker', description: 'Print the fixture marker' })
    expect(container.textContent).toContain('Print the fixture marker')
    expect(container.textContent).toContain('printf marker')
  })

  it('shows a failed read as an error', () => {
    const { container, meta } = renderResult('Read', { file_path: '/project/missing.ts' }, { success: false, content: 'File does not exist' })
    expect(container.textContent).toContain('File does not exist')
    expect(container.textContent).toContain(toolOutcomeLabel('failed'))
    expect(meta?.copyableContent()).toBe('File does not exist')
  })

  it('does not hide a failed todo update', () => {
    const { category, container } = renderResult('TodoWrite', { todos: [] }, { success: false, content: 'The task store is unavailable' })
    expect(category.kind).toBe('tool_result')
    expect(container.textContent).toContain('The task store is unavailable')
    expect(container.textContent).toContain(toolOutcomeLabel('failed'))
  })

  it('skips malformed todo entries without losing valid tasks', () => {
    const { container } = renderRequest('TodoWrite', {
      todos: [
        null,
        false,
        { content: 'Valid task', status: 'pending' },
      ],
    })
    expect(container.textContent).toContain('Valid task')
    expect(container.textContent).toContain('1 task')
  })

  it.each(['', 'Bash'])('renders an explicit file diff display for tool %s', (name) => {
    const { container, meta } = renderResult(name, {}, {
      success: true,
      display: {
        kind: 'file_diff',
        filePath: '/project/file.ts',
        truncated: true,
        structuredPatch: [
          {
            oldStart: 1,
            oldLines: 1,
            newStart: 1,
            newLines: 1,
            lines: ['-before', '+after'],
          },
        ],
      },
    })
    expect(queryAddedDiffLines(container)[0]?.textContent).toContain('after')
    expect(meta?.hasDiff).toBe(true)
    expect(meta?.copyableContent()).toContain('+after')
    expect(container.textContent).toContain(TRUNCATION_NOTICE)
  })

  it('copies file content without the native line-number prefixes', () => {
    const { meta } = renderResult('Read', { file_path: '/project/file.ts' }, { success: true, content: '1\tfirst\n2\tsecond' })
    expect(meta?.copyableContent()).toBe('first\nsecond')
  })

  it('renders native glob results with their truncation notice', () => {
    const { container } = renderResult('Glob', { pattern: '*.ts' }, { content: 'first.ts\nsecond.ts\n(Results are truncated. Consider using a more specific path or pattern.)' })
    expect(container.textContent).toContain('Found 2 files')
    expect(container.textContent).toContain('first.ts')
    expect(container.textContent).toContain('Output truncated')
  })

  it('renders grep count mode with native totals', () => {
    const { container } = renderResult('Grep', { pattern: 'answer', output_mode: 'count' }, { content: 'first.ts:2\nsecond.ts:1\n\nFound 3 total occurrences across 2 files. with pagination = limit: 250, offset: 0' })
    expect(container.textContent).toContain('3 matches in 2 files')
    expect(container.textContent).toContain('first.ts:2')
    expect(container.textContent).toContain('limit: 250')
  })

  it('renders fetched Markdown without inventing an HTTP status', async () => {
    const { container } = renderResult('WebFetch', { url: 'https://example.com' }, { content: '## Page title\n\n**Page body**' })
    await settleWorkerReplies()
    expect(container.querySelector('h2')?.textContent).toBe('Page title')
    expect(container.querySelector('strong')?.textContent).toBe('Page body')
    expect(container.textContent).not.toContain('200')
  })

  it('offers the expand control for unknown tool output and fades it collapsed', async () => {
    // An unknown tool now draws through the shared generic body, whose text blocks
    // render as markdown: the words always render and the collapsed state fades
    // them rather than slicing lines. The toolbar's offer and the fade agree.
    const output = Array.from({ length: COLLAPSED_RESULT_ROWS + 3 }, (_, index) => `result line ${index}`).join('\n')
    const collapsed = renderResult('FutureTool', {}, { content: output })
    await settleWorkerReplies()
    const expanded = renderResult('FutureTool', {}, { content: output }, true)
    await settleWorkerReplies()
    expect(collapsed.meta?.collapsible).toBe(true)
    expect(collapsed.container.querySelector(`.${toolResultCollapsed}`)).not.toBeNull()
    expect(expanded.container.querySelector(`.${toolResultCollapsed}`)).toBeNull()
    expect(expanded.container.textContent).toContain(`result line ${COLLAPSED_RESULT_ROWS + 2}`)
  })
})

describe('zcode rows on the shared tool path', () => {
  // A result with no request beside it states WHICH tool it belongs to. The row used
  // to draw a bare body, so a reader who scrolled past the request saw output with no
  // name on it.
  it('draws its own header when no request row sits beside the result', () => {
    const end = event('result', {
      result: { success: true, content: 'a.ts' },
    })
    const category = provider().transcript.classify(input(end))
    const { container } = render(() => renderMessageContent(end, {
      spanType: ZCODE_TOOL.Glob,
      premeasureMode: true,
      sources: testMessageSources({
        current: () => input(end),
      }),
    }, category, AgentProvider.ZCODE))
    expect(container.textContent).toContain(ZCODE_TOOL.Glob)
    expect(container.querySelector('.lucide-folder-search')).not.toBeNull()
  })

  it('draws a task-stop display through the shared status body', () => {
    const { container } = renderResult(ZCODE_TOOL.TaskOutput, {}, {
      success: true,
      display: {
        kind: 'task_stop',
        taskId: 'task-42',
        command: 'npm run dev',
        message: 'Stopped the task',
      },
    })
    expect(container.textContent).toContain('Stopped task task-42')
    expect(container.textContent).toContain('npm run dev')
    expect(container.querySelector('.lucide-octagon-x')).not.toBeNull()
  })
})

describe('zcode rows the agent never finished', () => {
  // The worker stores the call's OWN last frame and states what it concluded in its
  // metadata column. Nothing in the row's bytes claims a result the agent never sent.
  function renderRetained(frame: Record<string, unknown>, extra: Partial<ParsedMessageContent>) {
    const parsed = {
      ...input(frame),
      spanType: ZCODE_TOOL.Bash,
      ...extra,
    }
    const category = provider().transcript.classify(parsed)
    const view = render(() => renderMessageContent(frame, {
      spanType: ZCODE_TOOL.Bash,
      premeasureMode: true,
      sources: testMessageSources({
        current: () => parsed,
      }),
    }, category, AgentProvider.ZCODE, parsed.completion))
    return { ...view, category }
  }

  it('shows the partial output of a call a turn end cut short', () => {
    const { container, category } = renderRetained(
      event('progress', { outputBytes: 14, stdoutTail: 'partial output' }),
      { completion: MessageCompletion.INTERRUPTED },
    )
    expect(category.kind).toBe('tool_result')
    expect(container.textContent).toContain('partial output')
    expect(container.textContent).toContain('Interrupted')
  })

  it('states what the batch summary concluded about a call with no result', () => {
    const { container, category } = renderRetained(
      event('scheduled', {
        toolName: ZCODE_TOOL.Bash,
        input: { command: 'ls' },
      }),
      {
        messageMetadata: {
          [MESSAGE_METADATA_FIELD.ToolOutcome]: {
            [TOOL_OUTCOME.FieldSource]: TOOL_OUTCOME.SourceBatchSummary,
            [TOOL_OUTCOME.FieldOutcome]: TOOL_OUTCOME.OutcomeSucceeded,
          },
        },
      },
    )
    expect(category.kind).toBe('tool_result')
    const note = container.querySelector('[role="note"]')
    expect(note?.textContent).toContain('The agent sent no result for this call')
    expect(note?.textContent).toContain('no error')
    // An empty body would read as "the tool returned nothing", which the agent never
    // reported. The note is the whole answer.
    expect(container.textContent).not.toContain('[no output]')
  })
})
