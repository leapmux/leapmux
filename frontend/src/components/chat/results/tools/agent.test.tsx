import type { ResolvedCall } from './renderer'
import type { AgentRun } from '~/components/chat/model/tools/agent'
import type { ToolResultRenderContext } from '~/components/chat/renderContext'
import { fireEvent, render } from '@solidjs/testing-library'
import { beforeAll, describe, expect, it } from 'vitest'
import { createMessageUiState } from '~/components/chat/chatMessageUiState'
import { ToolMessage } from '~/components/chat/results/ToolMessage'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { checkKindModule } from '~/test-support/kindTestHarness'
import { elementText } from '~/test-support/messageRenderProbes'
import { toolCallFixture, toolRow } from '~/test-support/toolCallFixture'
import { subagentsFrom } from '../../renderContext'
import { agentRenderer } from './agent'
import { parsedCall } from './renderer'

// jsdom does not provide ResizeObserver, which the shared layouts observe with.
beforeAll(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
})

describe('agent renderer', () => {
  // The registry knows what the subagent DOES, where a launch may hold the tool's own
  // label alone (Codex's `spawnAgent` calls itself "Subagent"). The row then reads the
  // same as the Background tasks entry it points at.
  it('prefers the background-task title over the launch description', async () => {
    const call = toolCallFixture('agent', {
      request: { description: 'Subagent', prompt: 'Go.', registryKey: 'child-1' },
    })
    const navigation = subagentsFrom({
      backgroundTask: () => ({ title: 'Fix the failing build' }) as never,
    })
    if (navigation === undefined)
      throw new Error('The subagent test needs navigation capabilities')
    const context: ToolResultRenderContext = { subagents: navigation }
    expect(await elementText(agentRenderer.title(parsedCall(call), context))).toContain('Fix the failing build')
    // A key the registry does not answer for leaves the launch's own words.
    const emptyNavigation = subagentsFrom({
      backgroundTask: () => undefined,
    })
    if (emptyNavigation === undefined)
      throw new Error('The subagent test needs empty navigation capabilities')
    const empty: ToolResultRenderContext = { subagents: emptyNavigation }
    expect(await elementText(agentRenderer.title(parsedCall(call), empty))).toContain('Subagent')
  })

  it('draws a completed outcome when a paired result lists no agents', () => {
    const call = toolCallFixture('agent', {
      request: { description: 'Wait for agents', prompt: '' },
      result: { agents: [] },
    })
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)

    expect(container.textContent).toContain('Completed')
    expect(container.firstElementChild).not.toBeNull()
  })

  it('keeps the failed outcome for an empty paired result', () => {
    const call = toolCallFixture('agent', {
      status: 'failed',
      request: { description: 'Wait for agents', prompt: '' },
      result: { agents: [] },
    })
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)

    expect(container.textContent).toContain('Error')
    expect(container.textContent).not.toContain('Completed')
  })

  describe('the launch output', () => {
    const report: AgentRun = {
      description: 'Fix the build',
      agentId: 'a1',
      outcome: 'completed',
      metadata: [],
      body: 'Report',
    }

    it('draws the launch output after the cards, and copies it after the reports', () => {
      const call = toolCallFixture('agent', {
        request: { description: 'Run a workflow', prompt: '' },
        result: {
          agents: [report],
          launchOutput: 'LAUNCH_TEXT',
        },
      })
      const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)
      const text = container.textContent ?? ''
      expect(text).toContain('LAUNCH_TEXT')
      expect(text.indexOf('Fix the build')).toBeLessThan(text.indexOf('LAUNCH_TEXT'))
      expect(agentRenderer.resultMeta(call as ResolvedCall<'agent'>).copyableContent()).toBe('Report\n\nLAUNCH_TEXT')
    })

    it('draws no launch block and copies the reports alone for a launch with no text of its own', () => {
      const call = toolCallFixture('agent', {
        request: { description: 'Run a workflow', prompt: '' },
        result: {
          agents: [report],
        },
      })
      expect(agentRenderer.resultMeta(call as ResolvedCall<'agent'>).copyableContent()).toBe('Report')
    })

    it('collapses a long launch output', () => {
      const call = toolCallFixture('agent', {
        request: { description: 'Run a workflow', prompt: '' },
        result: {
          agents: [report],
          launchOutput: Array.from({ length: 40 }, (_, line) => `line ${line}`).join('\n'),
        },
      })
      expect(agentRenderer.resultMeta(call as ResolvedCall<'agent'>).collapsible).toBe(true)
    })
  })

  describe('statesOwnOutcome', () => {
    const card = (outcome: AgentRun['outcome']): AgentRun => ({
      description: 'Agent',
      agentId: 'a1',
      outcome,
      metadata: [],
      body: '',
    })
    const call = (status: 'completed' | 'failed', outcome: AgentRun['outcome']) => toolCallFixture('agent', {
      status,
      request: { description: 'Run a workflow', prompt: '' },
      result: {
        agents: [
          card(outcome),
        ],
      },
    }) as ResolvedCall<'agent'>

    it('keeps the shared header for a failed call whose cards all ended otherwise', () => {
      expect(agentRenderer.statesOwnOutcome?.(call('failed', 'completed'))).toBe(false)
    })

    it('lets the cards state a failed call that a card states as failed', () => {
      expect(agentRenderer.statesOwnOutcome?.(call('failed', 'failed'))).toBe(true)
    })

    it('lets the cards state a completed call', () => {
      expect(agentRenderer.statesOwnOutcome?.(call('completed', 'completed'))).toBe(true)
    })
  })

  it('isolates per-block UI state across multiple agent report bodies via blockKeyPrefix', async () => {
    const uiState = createMessageUiState({
      protectedIds: () => new Set(),
    })
    const diagram = '```mermaid\nflowchart LR\n  AgentA --> AgentB\n```'
    const call = toolCallFixture('agent', {
      request: { description: 'Parallel agents', prompt: '' },
      result: {
        agents: [
          {
            description: 'Agent 1',
            agentId: 'a1',
            statusLabel: 'completed',
            outcome: 'completed',
            metadata: [],
            body: diagram,
          },
          {
            description: 'Agent 2',
            agentId: 'a2',
            statusLabel: 'completed',
            outcome: 'completed',
            metadata: [],
            body: diagram,
          },
        ],
      },
    })
    const { container } = render(() => (
      <ToolMessage
        row={toolRow(call, 'result', { request: true })}
        context={{
          getBlockUiState: key => uiState.getBlockUiState('agent-msg', key),
          setBlockUiState: (key, val, opts) => uiState.setBlockUiState('agent-msg', key, val, opts),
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
  checkKindModule({
    kind: 'agent',
    request: { description: 'Fix the build', agentType: 'ci-fix', prompt: 'Run the tests.' },
    titlePart: 'Fix the build',
    result: {
      agents: [
        {
          description: 'Fix the build',
          agentId: 'a1',
          statusLabel: 'completed',
          outcome: 'completed',
          metadata: [],
          body: 'done',
        },
      ],
    },
    resultPart: 'done',
  })
})
