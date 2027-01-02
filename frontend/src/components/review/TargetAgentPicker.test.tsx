import type { TargetAgentOption } from '~/stores/draftComments.store'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { hoverForTooltip } from '~/test-support/clipStub'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { openMenu } from '~/test-support/menu'
import { draftTargetPickerProps } from './draftTargetAgent'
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
  const store = fakeDraftCommentsStore({
    writableAgents: () => agents,
    selectedTargetAgentId: selectedId,
    setSelectedTargetAgentId: setSelectedId,
    resolvedTargetAgent: () => agents.find(a => a.agentId === selectedId()) ?? agents[0],
    unsupportedAttachmentsFor: () => unsupported,
  })
  return { store, selectedId }
}

describe('TargetAgentPicker', () => {
  it('renders the resolved agent with branch and switches selection visibly', () => {
    const { store, selectedId } = makeStore(AGENTS)
    render(() => (
      <DraftCommentsContext.Provider value={store}>
        <TargetAgentPicker {...draftTargetPickerProps(store, () => undefined, () => undefined)} />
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
        <TargetAgentPicker {...draftTargetPickerProps(store, () => undefined, () => undefined)} />
      </DraftCommentsContext.Provider>
    ))
    vi.useFakeTimers()
    try {
      expect(hoverForTooltip(screen.getByTestId('target-agent-attachment-warning'))).toHaveTextContent('Codex does not support PDF attachments.')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('disables trigger cleanly when zero writable agents exist', () => {
    const { store } = makeStore([])
    render(() => (
      <DraftCommentsContext.Provider value={store}>
        <TargetAgentPicker {...draftTargetPickerProps(store, () => undefined, () => undefined)} />
      </DraftCommentsContext.Provider>
    ))
    const trigger = screen.getByTestId('target-agent-picker-trigger')
    expect(trigger).toBeDisabled()
    expect(trigger).toHaveTextContent('No writable agents')
  })

  it('shows what its host passes, without a draft comments store', () => {
    const [value, setValue] = createSignal<string | undefined>('agent-2')
    const [agents, setAgents] = createSignal(AGENTS)
    render(() => (
      <TargetAgentPicker
        agents={agents()}
        value={value()}
        onChange={setValue}
        label="Side Chat Agent"
        prefix="Ask:"
        emptyLabel="No agent"
        disabledReason={agents().length === 0 ? 'No agent on this Worker can answer side chats.' : undefined}
      />
    ))
    const trigger = screen.getByTestId('target-agent-picker-trigger')
    expect(trigger).toHaveAccessibleName(/^Side Chat Agent/)
    expect(trigger).toHaveTextContent('Ask:')
    expect(trigger).toHaveTextContent('Codex')
    expect(screen.queryByTestId('target-agent-attachment-warning')).not.toBeInTheDocument()
    openMenu('target-agent-picker')
    fireEvent.click(screen.getByTestId('target-agent-option-agent-1'))
    expect(trigger).toHaveTextContent('Claude')
    setAgents([])
    expect(trigger).toBeDisabled()
    expect(trigger).toHaveTextContent('No agent')
  })

  it('leaves the branch to the menu for a host without the room', () => {
    const branched = AGENTS.map(agent => ({ ...agent, branchLabel: 'feat/retry-jitter' }))
    const [hideBranch, setHideBranch] = createSignal(false)
    render(() => <TargetAgentPicker agents={branched} value="agent-1" onChange={() => {}} label="Side Chat Agent" prefix="About:" emptyLabel="No agent" hideBranch={hideBranch()} />)
    const trigger = screen.getByTestId('target-agent-picker-trigger')
    expect(trigger).toHaveTextContent('feat/retry-jitter')
    setHideBranch(true)
    expect(trigger).not.toHaveTextContent('feat/retry-jitter')
    openMenu('target-agent-picker')
    expect(screen.getByTestId('target-agent-option-agent-1')).toHaveTextContent('feat/retry-jitter')
  })
})
