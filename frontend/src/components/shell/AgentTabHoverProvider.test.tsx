import type { AgentTab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabDetails } from '~/stores/tab.helpers'
import { pointerEvent } from '~/test-support/pointer'
import { useAgentTabHover } from './agentTabHover'
import { AgentTabHoverProvider } from './AgentTabHoverProvider'

function mount() {
  const [disabled, setDisabled] = createSignal(false)
  const [mounted, setMounted] = createSignal(true)
  const [cost, setCost] = createSignal(0)
  const reads: string[] = []
  const sessionInfo = (id: string) => {
    reads.push(id)
    return { totalCostUsd: cost(), planFilePath: `/plans/${id}` }
  }
  function Row(props: { id: string }) {
    const tab = (): AgentTab => ({
      id: props.id,
      title: props.id,
      workspaceId: 'workspace',
      type: TabType.AGENT,
      workingDir: `/repo/${props.id}`,
    })
    const bind = useAgentTabHover(tab, () => tabDetails(tab(), 0), 'strip', disabled)
    return (
      <div ref={bind} data-testid={props.id}>
        <span>Icon</span>
        <span>Title</span>
        <span data-tab-hover-detail="">Notifications</span>
        <button type="button">Close</button>
      </div>
    )
  }
  render(() => (
    <AgentTabHoverProvider repoGitStore={createRepoGitStore()} sessionInfo={sessionInfo}>
      <Show when={mounted()}><Row id="first" /></Show>
      <Row id="second" />
    </AgentTabHoverProvider>
  ))
  const first = screen.getByTestId('first')
  const second = screen.getByTestId('second')
  return { first, second, reads, setDisabled, setMounted, setCost }
}

function over(element: HTMLElement, pointerType = 'mouse', buttons = 0) {
  element.dispatchEvent(pointerEvent('pointerover', { pointerType, buttons }))
}

describe('AgentTabHoverProvider', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('loads only the hovered session and keeps the same live card across the row and its copy buttons', () => {
    const { first, second, reads, setCost } = mount()
    over(second)
    fireEvent.pointerLeave(second)
    over(within(first).getByText('Icon'))
    vi.advanceTimersByTime(SHOW_DELAY_MS - 1)
    expect(reads).toEqual([])
    over(within(first).getByText('Title'))
    vi.advanceTimersByTime(1)
    const card = screen.getByTestId('agent-tab-info')
    expect(reads).toEqual(['first'])
    expect(card).toHaveTextContent('/plans/first')
    expect(card).toHaveTextContent('$0.0000')
    setCost(1.25)
    expect(card).toHaveTextContent('$1.2500')
    fireEvent.pointerLeave(first)
    fireEvent.pointerEnter(card)
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.getByTestId('agent-tab-info')).toBe(card)
    fireEvent.pointerDown(within(card).getByRole('button', { name: 'Copy Directory Path' }))
    expect(card).toBeInTheDocument()
    fireEvent.pointerLeave(card)
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(card).not.toBeInTheDocument()
  })

  it('allows the pointer to cross the row actions on the way to the card', () => {
    const { first } = mount()
    over(first)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const card = screen.getByTestId('agent-tab-info')
    over(within(first).getByRole('button'))
    fireEvent.pointerLeave(first)
    fireEvent.pointerEnter(card)
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(card).toBeInTheDocument()
  })

  it('keeps the card open during focus changes until the window loses focus', () => {
    const { first } = mount()
    within(first).getByRole('button').focus()
    over(first)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const card = screen.getByTestId('agent-tab-info')
    within(card).getByRole('button', { name: 'Copy Directory Path' }).focus()
    expect(card).toBeInTheDocument()
    fireEvent.blur(window)
    expect(card).not.toBeInTheDocument()
  })

  it('keeps a separate tooltip from competing with the session card', () => {
    const { first } = mount()
    over(first)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByTestId('agent-tab-info')).toBeVisible()
    over(within(first).getByText('Notifications'))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByTestId('agent-tab-info')).toBeNull()
  })

  it('ignores touch and drag, cancels pending work, and dismisses on edit or unmount', () => {
    const { first, second, reads, setDisabled, setMounted } = mount()
    over(first, 'touch')
    over(second, 'mouse', 1)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(reads).toEqual([])
    over(first)
    over(within(first).getByRole('button'))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(reads).toEqual([])
    over(first)
    fireEvent.pointerDown(first)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(reads).toEqual([])
    over(first)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByTestId('agent-tab-info')).toBeInTheDocument()
    setDisabled(true)
    expect(screen.queryByTestId('agent-tab-info')).toBeNull()
    setDisabled(false)
    over(first)
    setMounted(false)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByTestId('agent-tab-info')).toBeNull()
    over(second)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByTestId('agent-tab-info')).toHaveTextContent('/plans/second')
    fireEvent.scroll(second.parentElement!)
    expect(screen.queryByTestId('agent-tab-info')).toBeNull()
  })
})
