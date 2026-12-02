import type { AgentRun } from '../model/tools/agent'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import { fireEvent, render } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { BackgroundTaskRole } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { subagentsFrom } from '../renderContext'
import { toolResultCollapsed } from '../toolStyles.css'
import { AgentResultBody } from './agentResult'
import '~/components/chat/providers'

function source(body: string): AgentRun {
  return {
    description: 'Read the module',
    agentId: 'owned-child',
    outcome: 'completed',
    metadata: [
      { label: 'Agent ID', value: 'NATIVE_AGENT_OUTPUT' },
    ],
    body,
  }
}

describe('AgentResultBody', () => {
  it.each([false, true])('marks the report without marking properties or the body label when expanded is %s', async (expanded) => {
    const body = [
      'NATIVE_AGENT_OUTPUT',
      ...Array.from({ length: 8 }, (_, index) => `report line ${index}`),
      'NATIVE_AGENT_LAST',
    ].join('\n')
    const { container } = render(() => (
      <AgentResultBody
        source={{
          ...source(body),
          bodyLabel: 'Report',
        }}
        context={{
          getMessageUiState: () => expanded,
        }}
      />
    ))
    await settleWorkerReplies()
    const outputs = container.querySelectorAll('[data-tool-output-preview]')
    expect(outputs).toHaveLength(1)
    expect(outputs[0]?.textContent).toContain('NATIVE_AGENT_OUTPUT')
    expect(outputs[0]?.textContent).not.toContain('Report')
    // A Markdown report always shows its full text. Collapse only adds the fade class.
    expect(outputs[0]?.textContent).toContain('NATIVE_AGENT_LAST')
    expect(outputs[0]?.classList.contains(toolResultCollapsed)).toBe(!expanded)
    expect(container.textContent).toContain('Report')
    // The property value repeats the report marker, so compare element positions, not text offsets.
    const property = [
      ...container.querySelectorAll('div'),
    ].find(element => element.textContent?.startsWith('Agent ID:') && element.children.length === 2)
    if (!property || !outputs[0])
      throw new Error('The agent fixture requires its property row and its report.')
    expect(property.compareDocumentPosition(outputs[0]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('does not certify metadata as output when the report is empty', () => {
    const { container } = render(() => <AgentResultBody source={source('')} />)
    expect(container.textContent).toContain('NATIVE_AGENT_OUTPUT')
    expect(container.querySelector('[data-tool-output-preview]')).toBeNull()
  })

  describe('the identity of a run', () => {
    type SubagentHost = Parameters<typeof subagentsFrom>[0]

    function registryRow(over: Partial<BackgroundTaskItem> = {}): BackgroundTaskItem {
      return {
        role: BackgroundTaskRole.CHILD_TASK,
        rowKey: 'cascade-a',
        kind: 'subagent',
        childAgentId: 'child-agent-a',
        title: 'Registry title',
        activity: '',
        status: 'succeeded',
        ...over,
      }
    }

    function run(over: Partial<AgentRun> = {}): AgentRun {
      return {
        description: 'Verify G01',
        registryKey: 'cascade-a',
        agentId: 'cascade-a',
        outcome: 'completed',
        metadata: [],
        body: '',
        ...over,
      }
    }

    /** The run of `run` with no registry key. */
    function unkeyedRun(over: Partial<AgentRun> = {}): AgentRun {
      const { registryKey: _registryKey, ...unkeyed } = run(over)
      return unkeyed
    }

    function renderRun(source: AgentRun, host: SubagentHost) {
      const subagents = subagentsFrom(host)
      return render(() => (
        <AgentResultBody
          source={source}
          {...(subagents !== undefined
            ? {
                context: { subagents },
              }
            : {})}
        />
      ))
    }

    it('opens the tab of an agent whose registry row owns a transcript', () => {
      const row = registryRow()
      const openSubagent = vi.fn()
      const { getByTestId, container } = renderRun(run(), {
        backgroundTask: key => key === 'cascade-a'
          ? row
          : undefined,
        openSubagent,
      })
      const link = getByTestId('agent-run-open')
      expect(link.tagName).toBe('BUTTON')
      expect(link).toHaveTextContent('Verify G01')
      expect(container.textContent).toContain('Agent "Verify G01" completed')
      fireEvent.click(link)
      expect(openSubagent).toHaveBeenCalledExactlyOnceWith(row)
    })

    it('opens the tab of a workflow row that owns a transcript', () => {
      const row = registryRow({ kind: 'workflow' })
      const openSubagent = vi.fn()
      const { getByTestId } = renderRun(run(), {
        backgroundTask: () => row,
        openSubagent,
      })
      fireEvent.click(getByTestId('agent-run-open'))
      expect(openSubagent).toHaveBeenCalledExactlyOnceWith(row)
    })

    it('names a run with no description by its registry title, and opens it', () => {
      const openSubagent = vi.fn()
      const { getByTestId, container } = renderRun(run({ description: '' }), {
        backgroundTask: () => registryRow(),
        openSubagent,
      })
      expect(getByTestId('agent-run-open')).toHaveTextContent('Registry title')
      expect(container.textContent).toContain('Agent "Registry title" completed')
    })

    const plainHosts: ReadonlyArray<readonly [string, () => SubagentHost]> = [
      [
        'no opener',
        () => ({
          backgroundTask: () => registryRow(),
        }),
      ],
      [
        'no registry row',
        () => ({
          backgroundTask: () => undefined,
          openSubagent: vi.fn(),
        }),
      ],
      [
        'a shell row',
        () => ({
          backgroundTask: () => registryRow({ kind: 'shell' }),
          openSubagent: vi.fn(),
        }),
      ],
      [
        'a row with no transcript',
        () => ({
          backgroundTask: () => registryRow({ childAgentId: '' }),
          openSubagent: vi.fn(),
        }),
      ],
    ]

    it.each(plainHosts)('keeps the identity plain text for %s', (_name, host) => {
      const { queryByTestId, container } = renderRun(run(), host())
      expect(queryByTestId('agent-run-open')).toBeNull()
      expect(container.textContent).toContain('Agent "Verify G01" completed')
    })

    it('keeps the identity plain text for a run with no registry key', () => {
      const openSubagent = vi.fn()
      const { queryByTestId, container } = renderRun(unkeyedRun(), {
        backgroundTask: () => registryRow(),
        openSubagent,
      })
      expect(queryByTestId('agent-run-open')).toBeNull()
      expect(container.textContent).toContain('Agent "Verify G01" completed')
    })

    it('names a run with no description and no registry title by its agent id, unquoted', () => {
      const openSubagent = vi.fn()
      const { getByTestId, container } = renderRun(run({ description: '' }), {
        backgroundTask: () => registryRow({ title: '' }),
        openSubagent,
      })
      expect(getByTestId('agent-run-open')).toHaveTextContent('cascade-a')
      expect(container.textContent).toContain('Agent cascade-a completed')
    })

    it('states only the word Agent and the state for a run with no identity', () => {
      const { queryByTestId, container } = renderRun(unkeyedRun({ description: '', agentId: '' }), undefined)
      expect(queryByTestId('agent-run-open')).toBeNull()
      expect(container.querySelector('span')?.closest('div')?.textContent).toContain('Agent completed')
    })

    it('states no trailing state for a run whose state is unknown', () => {
      const { container } = renderRun(run({ outcome: 'unknown' }), undefined)
      expect(container.textContent).toContain('Agent "Verify G01"')
      expect(container.textContent).not.toContain('Agent "Verify G01" ')
    })
  })
  describe('the state of a run', () => {
    function registryRow(over: Partial<BackgroundTaskItem> = {}): BackgroundTaskItem {
      return {
        role: BackgroundTaskRole.CHILD_TASK,
        rowKey: 'cascade-a',
        kind: 'subagent',
        childAgentId: 'child-agent-a',
        title: 'Registry title',
        activity: '',
        status: 'succeeded',
        ...over,
      }
    }

    function run(over: Partial<AgentRun> = {}): AgentRun {
      return {
        description: 'Verify G01',
        registryKey: 'cascade-a',
        agentId: 'cascade-a',
        outcome: 'unknown',
        metadata: [],
        body: '',
        ...over,
      }
    }

    function renderWithRow(source: AgentRun, row: BackgroundTaskItem) {
      const subagents = subagentsFrom({
        backgroundTask: () => row,
      })
      return render(() => (
        <AgentResultBody
          source={source}
          {...(subagents !== undefined
            ? {
                context: { subagents },
              }
            : {})}
        />
      ))
    }

    it('takes the state of its registry row when the provider stated none', () => {
      const { container } = renderWithRow(run(), registryRow({ status: 'stopped' }))
      expect(container.textContent).toContain('Agent "Verify G01" stopped')
    })

    it('states an interrupted registry row in its own word', () => {
      const { container } = renderWithRow(run(), registryRow({ status: 'interrupted' }))
      expect(container.textContent).toContain('Agent "Verify G01" interrupted')
    })

    it('states nothing for a registry row that states no ended or running state', () => {
      const { container } = renderWithRow(run(), registryRow({ status: 'pending' }))
      expect(container.textContent).toContain('Agent "Verify G01"')
      expect(container.textContent).not.toContain('Agent "Verify G01" ')
    })

    it('keeps the word that the provider stated over the registry row', () => {
      const { container } = renderWithRow(run({ statusLabel: 'paused' }), registryRow({ status: 'stopped' }))
      expect(container.textContent).toContain('Agent "Verify G01" paused')
      expect(container.textContent).not.toContain('stopped')
    })

    it('keeps the outcome that the provider stated over the registry row', () => {
      const { container } = renderWithRow(run({ outcome: 'completed' }), registryRow({ status: 'failed' }))
      expect(container.textContent).toContain('Agent "Verify G01" completed')
    })
  })
})
