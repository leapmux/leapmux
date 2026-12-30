import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentInputQueuePauseReason } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentInputQueuePauseBanner, pauseSentence } from './AgentInputQueuePauseBanner'

describe('AgentInputQueuePauseBanner', () => {
  it('renders nothing while the queue runs', () => {
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused={false} reason={AgentInputQueuePauseReason.MANUAL} />
    ))
    expect(screen.queryByTestId('queue-pause-banner')).not.toBeInTheDocument()
  })

  it('shows the banner with an empty queue, which is the case with no other signal', () => {
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.INTERRUPTED} />
    ))
    expect(screen.getByTestId('queue-pause-banner')).toHaveTextContent(
      'Queue paused because the agent was interrupted.',
    )
  })

  it('states the cause for every automatic pause reason', () => {
    const cases: [AgentInputQueuePauseReason, string][] = [
      // Another agent can interrupt this one with the CLI, so the sentence blames nobody.
      [AgentInputQueuePauseReason.INTERRUPTED, 'the agent was interrupted'],
      // The Worker also restarts for an update, a crash, or a reboot.
      [AgentInputQueuePauseReason.WORKER_RESTARTED, 'LeapMux restarted while the agent worked'],
      [AgentInputQueuePauseReason.AGENT_STOPPED, 'the agent stopped'],
      [AgentInputQueuePauseReason.DELIVERY_FAILED, 'did not reach the agent'],
      [AgentInputQueuePauseReason.DELIVERY_UNCERTAIN, 'may not have reached the agent'],
      // A read of the worker's own store failed. AGENT_STOPPED would have told the
      // reader the agent stopped, which is false for a database error -- and this
      // sentence is exactly what the banner prints.
      [AgentInputQueuePauseReason.STORE_FAULT, 'could not read its own data'],
      [AgentInputQueuePauseReason.PROCESS_RECOVERY, 'waiting for login recovery'],
      [AgentInputQueuePauseReason.RUN_ENDED, 'This run has ended. Send a message to continue it.'],
    ]
    for (const [reason, fragment] of cases)
      expect(pauseSentence(reason)).toContain(fragment)
  })

  it('has a sentence of its own for every reason but UNSPECIFIED', () => {
    const reasons = Object.values(AgentInputQueuePauseReason)
      .filter((value): value is AgentInputQueuePauseReason => typeof value === 'number' && value !== AgentInputQueuePauseReason.UNSPECIFIED)
    expect(new Set(reasons.map(pauseSentence)).size).toBe(reasons.length)
  })

  // An ended run has nothing to resume, unless a message of another agent waits.
  it('offers to resume an ended run only while an input waits', () => {
    const [waiting, setWaiting] = createSignal(0)
    render(() => (
      <AgentInputQueuePauseBanner paused reason={AgentInputQueuePauseReason.RUN_ENDED} waitingInputs={waiting()} />
    ))
    expect(screen.getByTestId('queue-pause-banner')).toHaveTextContent('This run has ended. Send a message to continue it.')
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    setWaiting(1)
    expect(screen.getByRole('button', { name: 'Resume' })).toBeEnabled()
    setWaiting(0)
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('offers to resume for every other reason, also with an empty queue', () => {
    const reasons = Object.values(AgentInputQueuePauseReason)
      .filter((value): value is AgentInputQueuePauseReason => typeof value === 'number')
      .filter(reason => reason !== AgentInputQueuePauseReason.RUN_ENDED && reason !== AgentInputQueuePauseReason.PROCESS_RECOVERY)
    for (const reason of reasons) {
      const { unmount } = render(() => <AgentInputQueuePauseBanner paused reason={reason} waitingInputs={0} />)
      expect(screen.getByRole('button', { name: 'Resume' }), AgentInputQueuePauseReason[reason]).toBeInTheDocument()
      unmount()
    }
  })

  it('blames the user for no pause', () => {
    const reasons = Object.values(AgentInputQueuePauseReason).filter(value => typeof value === 'number')
    expect(reasons).toContain(AgentInputQueuePauseReason.WORKER_RESTARTED)
    for (const reason of reasons)
      expect(pauseSentence(reason)).not.toMatch(/because you/)
  })

  it('describes the state, never a cause, when the Worker gives no reason', () => {
    // Inventing a cause is worse than describing the state, so UNSPECIFIED
    // reads exactly as the manual pause does.
    expect(pauseSentence(AgentInputQueuePauseReason.UNSPECIFIED))
      .toBe(pauseSentence(AgentInputQueuePauseReason.MANUAL))
    expect(pauseSentence(AgentInputQueuePauseReason.UNSPECIFIED)).not.toContain('because')
  })

  it('falls back to the UNSPECIFIED sentence for a reason this build does not know', () => {
    // A Worker ahead of this client sends an enum value the generated table has
    // no key for. The banner must still say something, and UNSPECIFIED is
    // already the "the Worker told us nothing" bucket.
    expect(pauseSentence(99 as AgentInputQueuePauseReason))
      .toBe(pauseSentence(AgentInputQueuePauseReason.UNSPECIFIED))
  })

  it('resumes from its own button', async () => {
    const onResume = vi.fn()
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.MANUAL} onResume={onResume} />
    ))
    await fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(onResume).toHaveBeenCalledTimes(1)
  })

  it('survives a Resume press with no handler attached', () => {
    // `onResume` is optional so this component renders standalone here. The one
    // production caller always supplies it, so the press must not throw for a
    // test that does not.
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.MANUAL} />
    ))
    expect(() => fireEvent.click(screen.getByRole('button', { name: 'Resume' }))).not.toThrow()
  })

  it('disables recovery without a process and never offers Resume', () => {
    render(() => <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.PROCESS_RECOVERY} />)
    expect(screen.getByRole('button', { name: 'Recover Login' })).toBeDisabled()
    expect(screen.getAllByRole('status')).toHaveLength(1)
  })

  it('keeps the separate pause reason while login is required', () => {
    render(() => <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.INTERRUPTED} recoveryRequired providerLabel="Codex" busy onRecover={vi.fn()} />)
    expect(screen.getByRole('status')).toHaveTextContent('Queue paused because the agent was interrupted. Codex needs login recovery.')
    expect(screen.getByRole('button', { name: 'Recover Login' })).toBeDisabled()
  })

  it('requests login recovery without resuming the queue', async () => {
    const onResume = vi.fn()
    const onRecover = vi.fn()
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.PROCESS_RECOVERY} onResume={onResume} onRecover={onRecover} />
    ))
    await fireEvent.click(screen.getByRole('button', { name: 'Recover Login' }))
    expect(onRecover).toHaveBeenCalledOnce()
    expect(onResume).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
  })

  it('offers failover before the primary login recovery action', () => {
    const onFailover = vi.fn()
    const onRecover = vi.fn()
    render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.PROCESS_RECOVERY} onRecover={onRecover} onFailover={onFailover} />
    ))
    const [failover, recover] = screen.getAllByRole('button')
    expect(failover).toHaveTextContent('Failover…')
    expect(recover).toHaveTextContent('Recover Login')
    fireEvent.click(failover!)
    expect(onFailover).toHaveBeenCalledOnce()
    expect(onRecover).not.toHaveBeenCalled()
  })

  it('keeps the live region mounted while the queue runs, so a later pause announces', () => {
    const { container } = render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused={false} reason={AgentInputQueuePauseReason.MANUAL} />
    ))
    // A live region that appears together with its text announces nothing on
    // several screen readers, and four of the five reasons arrive unprompted.
    const live = container.querySelector('[role="status"]')
    expect(live).not.toBeNull()
    expect(live).toHaveTextContent('')
  })

  it('puts the sentence in the live region once paused', () => {
    const { container } = render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.AGENT_STOPPED} />
    ))
    expect(container.querySelector('[role="status"]')).toHaveTextContent(
      'Queue paused because the agent stopped.',
    )
  })

  it('holds the sentence in ONE node, so a screen reader hears it once', () => {
    const sentence = 'Queue paused because the agent stopped.'
    const { container } = render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused reason={AgentInputQueuePauseReason.AGENT_STOPPED} />
    ))
    // A second copy beside the live region reaches the accessibility tree too,
    // so the reader hears the sentence twice and a by-text lookup resolves two
    // elements. The visible banner IS the live region here; only its class
    // swaps.
    const carriers = [
      ...container.querySelectorAll('*'),
    ].filter(el => el.textContent === sentence)
    expect(carriers).toHaveLength(1)
    expect(container.querySelector('[role="status"]')).toContainElement(carriers[0] as HTMLElement)
  })

  it('keeps the live region out of flow while the queue runs, so it takes no gap', () => {
    const { container } = render(() => (
      <AgentInputQueuePauseBanner waitingInputs={0} paused={false} reason={AgentInputQueuePauseReason.MANUAL} />
    ))
    // `inputArea` is a flex column with a `gap`, so an in-flow empty child
    // would open a gap above the queue. `srOnly` is `position: absolute`, which
    // takes the node out of that flow. It also carries no test id while the
    // queue runs, so a locator cannot resolve a banner that is not showing.
    const live = container.querySelector('[role="status"]')!
    expect(live.className).toContain('srOnly')
    expect(live).not.toHaveAttribute('data-testid')
  })
})
