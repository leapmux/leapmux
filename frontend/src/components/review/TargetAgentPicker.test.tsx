import type { DraftCommentsStore, TargetAgentOption } from '~/stores/draftComments.store'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { openMenu } from '~/test-support/menu'
import { TargetAgentPicker } from './TargetAgentPicker'

const AGENTS: TargetAgentOption[] = [
  {
    agentId: 'agent-1',
    workerId: 'w-1',
    title: 'Claude Code',
    agentProvider: AgentProvider.CLAUDE_CODE,
    branchLabel: 'fix-auth',
    workingDir: '/repo',
    activityState: AgentActivityState.IDLE,
    isBusy: false,
    capabilities: undefined,
  },
  {
    agentId: 'agent-2',
    workerId: 'w-1',
    title: 'Codex',
    agentProvider: AgentProvider.CODEX,
    branchLabel: 'main',
    workingDir: '/repo',
    activityState: AgentActivityState.WORKING,
    isBusy: true,
    capabilities: undefined,
  },
]

function makeStore(agents: TargetAgentOption[], unsupported: string[] = []) {
  const [selectedId, setSelectedId] = createSignal<string | undefined>(undefined)
  const store = {
    allDrafts: () => [],
    draftCount: () => 0,
    draftsForFile: () => [],
    draftsForArtifact: () => [],
    draftsForChat: () => [],
    offlineDraftWorkers: () => [],
    participatingWorkers: () => new Set(),
    getAttachment: vi.fn(),
    addComment: vi.fn(),
    updateComment: vi.fn(),
    deleteComment: vi.fn(),
    writableAgents: () => agents,
    selectedTargetAgentId: selectedId,
    setSelectedTargetAgentId: setSelectedId,
    resolvedTargetAgent: () => agents.find(a => a.agentId === selectedId()) ?? agents[0],
    unsupportedAttachmentsFor: () => unsupported,
    sending: () => false,
    sendDrafts: vi.fn(),
    refresh: vi.fn(),
    clearAll: vi.fn(),
  } as unknown as DraftCommentsStore
  return { store, selectedId }
}

describe('TargetAgentPicker', () => {
  it('renders the resolved agent with branch and switches selection visibly', () => {
    const { store, selectedId } = makeStore(AGENTS)
    render(() => (
      <DraftCommentsContext.Provider value={store}>
        <TargetAgentPicker />
      </DraftCommentsContext.Provider>
    ))

    const trigger = screen.getByTestId('target-agent-picker-trigger')
    expect(trigger).toHaveTextContent('Claude Code')
    expect(trigger).toHaveTextContent('fix-auth')

    openMenu('target-agent-picker')
    fireEvent.click(screen.getByTestId('target-agent-option-agent-2'))
    expect(selectedId()).toBe('agent-2')
    expect(trigger).toHaveTextContent('Codex')
    expect(trigger).toHaveTextContent('main')
  })

  it('shows warning icon when selected agent does not support an attachment', () => {
    const { store } = makeStore(AGENTS, ['Codex does not support PDF attachments.'])
    render(() => (
      <DraftCommentsContext.Provider value={store}>
        <TargetAgentPicker />
      </DraftCommentsContext.Provider>
    ))
    expect(screen.getByTestId('target-agent-attachment-warning')).toBeInTheDocument()
  })

  it('disables trigger cleanly when zero writable agents exist', () => {
    const { store } = makeStore([])
    render(() => (
      <DraftCommentsContext.Provider value={store}>
        <TargetAgentPicker />
      </DraftCommentsContext.Provider>
    ))
    const trigger = screen.getByTestId('target-agent-picker-trigger')
    expect(trigger).toBeDisabled()
    expect(trigger).toHaveTextContent('No writable agents')
  })
})
