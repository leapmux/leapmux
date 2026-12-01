import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { ZCODE_EVENT, ZCODE_TOOL, ZCODE_TOOL_KIND } from '~/generated/contracts/zcode-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { testMessageSources } from '~/test-support/messageRenderSources'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import { toolBodyContent, toolUseHeader } from '../../toolStyles.css'
import { resolveMessageForRendering } from '../registry'
import { ZCODE_DISPLAY } from './protocol'
import { ZCodeRowView } from './testUtils'

function toolEvent(kind: string, payload: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    type: ZCODE_EVENT.ToolUpdated,
    payload: { kind, toolCallId: 'call-1', ...payload },
  }
}

function scheduled(toolName: string, input: Record<string, unknown> = {}) {
  return toolEvent(ZCODE_TOOL_KIND.Scheduled, { toolName, input })
}

function parsedOf(parent: Record<string, unknown>) {
  return resolveMessageForRendering({
    rawText: '',
    topLevel: parent,
    parentObject: parent,
    wrapper: null,
  }, AgentProvider.ZCODE)
}

describe('zcode assistant renderer', () => {
  it('renders the model-response text', async () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={{
        type: ZCODE_EVENT.SessionUpdated,
        payload: { content: 'the answer', stopReason: 'stop' },
      }}
      />
    ))
    await settleWorkerReplies()
    expect(container.textContent).toContain('the answer')
  })

  it('renders nothing for an empty model-response', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={{
        type: ZCODE_EVENT.SessionUpdated,
        payload: { content: '', stopReason: 'tool-calls' },
      }}
      />
    ))
    expect(container.textContent).toBe('')
  })
})

describe('zcode tool execution renderer', () => {
  it('shows the grep path below the pattern without repeating the arguments as JSON', () => {
    const { container } = render(() => <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Grep, { pattern: 'answer', path: '/project/src' })} context={{ workingDir: '/project' }} />)
    expect(container.querySelector(`.${toolUseHeader}`)?.textContent).toBe('"answer"')
    expect(container.querySelector(`.${toolBodyContent}`)?.textContent).toBe('src')
  })

  it('shows a glob header without a repeated JSON body', () => {
    const { container } = render(() => <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Glob, { pattern: '*.ts', path: '/project/src' })} context={{ workingDir: '/project' }} />)
    expect(container.querySelector(`.${toolUseHeader}`)?.textContent).toBe('*.ts src')
    expect(container.querySelector(`.${toolBodyContent}`)).toBeNull()
  })

  it('renders a Bash command in the title', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Bash, { command: 'ls -la /tmp' })} />
    ))
    expect(container.textContent).toContain('ls -la /tmp')
  })

  it('renders a Read with the file path and, when present, the requested range', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Read, {
        file_path: '/tmp/a.ts',
        offset: 10,
        limit: 5,
      })}
      />
    ))
    expect(container.textContent).toContain('/tmp/a.ts')
    // `limit` is a line COUNT, so the inclusive last line is offset + limit - 1.
    expect(container.textContent).toContain('10–14')
  })

  it('renders a Write and an Edit with the file path', () => {
    const { container: write } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Write, { file_path: '/tmp/new.ts' })} />
    ))
    expect(write.textContent).toContain('/tmp/new.ts')

    const { container: edit } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Edit, { file_path: '/tmp/a.ts' })} />
    ))
    expect(edit.textContent).toContain('/tmp/a.ts')
  })

  it('renders a subagent spawn with its description and prompt', async () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Agent, {
        description: 'check tests',
        prompt: 'run the failing ones',
      })}
      />
    ))
    await settleWorkerReplies()
    expect(container.textContent).toContain('check tests')
    expect(container.textContent).not.toContain('Agent: check tests')
    expect(container.textContent).toContain('run the failing ones')
  })

  it('renders a Grep with its pattern', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.Grep, { pattern: 'TODO' })} />
    ))
    expect(container.textContent).toContain('TODO')
  })

  // A tool with no dedicated renderer still opens a span, titled with its own name,
  // rather than falling through to a raw JSON bubble.
  it('renders an unknown tool by its name', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled('SomeToolAddedLater', { arg: 1 })} />
    ))
    expect(container.textContent).toContain('SomeToolAddedLater')
  })
})

describe('zcode tool result renderer', () => {
  it('renders a Bash result through the shared command-result body', () => {
    const { container } = render(() => (
      <ZCodeRowView
        parsed={toolEvent(ZCODE_TOOL_KIND.Result, {
          result: {
            content: 'total 48\nfile1',
            perf: {
              detail: {
                kind: 'command',
                command: { exitCode: 0 },
              },
            },
          },
        })}
        context={{ spanType: ZCODE_TOOL.Bash }}
      />
    ))
    expect(container.textContent).toContain('file1')
  })

  it('renders a numbered Read result as numbered lines', async () => {
    const { container } = render(() => (
      <ZCodeRowView
        parsed={toolEvent(ZCODE_TOOL_KIND.Result, {
          result: { content: '1\talpha\n2\tbeta' },
        })}
        context={{ spanType: ZCODE_TOOL.Read }}
      />
    ))
    await settleWorkerReplies()
    const text = composedTextContent(container)
    expect(text).toContain('alpha')
    expect(text).toContain('beta')
  })

  it('renders an Edit structured-patch result as a diff', async () => {
    const { container } = render(() => (
      <ZCodeRowView
        parsed={toolEvent(ZCODE_TOOL_KIND.Result, {
          result: {
            display: {
              kind: ZCODE_DISPLAY.FileDiff,
              filePath: '/tmp/a.ts',
              structuredPatch: [
                {
                  oldStart: 1,
                  oldLines: 1,
                  newStart: 1,
                  newLines: 1,
                  lines: ['-oldMarker', '+newMarker'],
                },
              ],
            },
          },
        })}
        context={{ spanType: ZCODE_TOOL.Edit }}
      />
    ))
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('newMarker')
  })

  // A failed edit renders its error text, not the attempted substitution.
  it('renders a failed Edit as the error text, not the attempted patch', () => {
    const { container } = render(() => (
      <ZCodeRowView
        parsed={toolEvent(ZCODE_TOOL_KIND.Error, {
          error: { message: 'old_string not found' },
          result: {
            display: {
              kind: ZCODE_DISPLAY.FileDiff,
              filePath: '/tmp/a.ts',
              structuredPatch: [
                {
                  oldStart: 1,
                  oldLines: 1,
                  newStart: 1,
                  newLines: 1,
                  lines: ['-wouldHaveBeenOld', '+wouldHaveBeenNew'],
                },
              ],
            },
          },
        })}
        context={{
          spanType: ZCODE_TOOL.Edit,
          sources: testMessageSources({
            request: () => (parsedOf(scheduled(ZCODE_TOOL.Edit, {
              file_path: '/tmp/a.ts',
              old_string: 'wouldHaveBeenOld',
              new_string: 'wouldHaveBeenNew',
            }))),
          }),
        }}
      />
    ))
    expect(container.textContent).toContain('old_string not found')
    expect(container.textContent).not.toContain('wouldHaveBeenNew')
  })

  it('renders an unknown-tool result as the result content', async () => {
    const { container } = render(() => (
      <ZCodeRowView
        parsed={toolEvent(ZCODE_TOOL_KIND.Result, {
          result: { content: 'a/b.ts' },
        })}
        context={{ spanType: 'SomeToolAddedLater' }}
      />
    ))
    await settleWorkerReplies()
    expect(container.textContent).toContain('a/b.ts')
  })
})

describe('zcode TodoWrite renderer', () => {
  it('draws the list as a checklist rather than as raw JSON', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.TodoWrite, {
        todos: [
          { content: 'Write the parser', status: 'in_progress', activeForm: 'Writing the parser' },
          { content: 'Add tests', status: 'pending' },
        ],
      })}
      />
    ))
    expect(container.textContent).toContain('2 tasks')
    // A running row reads as its activeForm; a pending one reads as its content.
    expect(container.textContent).toContain('Writing the parser')
    expect(container.textContent).toContain('Add tests')
    expect(container.textContent).not.toContain('"status"')
  })

  // A request row never reads its result, and the empty list it carries previews
  // nothing: only the result can state that the call cleared the list.
  it('leaves the cleared state of an emptied list to the result row', () => {
    const request = scheduled(ZCODE_TOOL.TodoWrite, { todos: [] })
    const running = render(() => <ZCodeRowView parsed={request} />)
    expect(running.container.textContent).toContain('To-do list')
    expect(running.container.textContent).not.toContain('cleared')

    const end = toolEvent(ZCODE_TOOL_KIND.Result, {
      result: { success: true, content: '' },
    })
    const ended = render(() => (
      <ZCodeRowView
        parsed={end}
        context={{
          spanType: ZCODE_TOOL.TodoWrite,
          sources: testMessageSources({
            current: () => parsedOf(end),
            request: () => parsedOf(request),
          }),
        }}
      />
    ))
    expect(ended.container.textContent).toContain('To-do list cleared')
  })

  // An input with no todos array is not a to-do row; the generic tool card still
  // states which tool ran instead of drawing an empty list.
  it('falls back to the generic row when the input carries no todos', () => {
    const { container } = render(() => (
      <ZCodeRowView parsed={scheduled(ZCODE_TOOL.TodoWrite, { note: 'nothing' })} />
    ))
    expect(container.textContent).toContain(ZCODE_TOOL.TodoWrite)
    expect(container.textContent).toContain('nothing')
  })
})
