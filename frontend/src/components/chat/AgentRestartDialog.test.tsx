import type { RestartReview } from '~/components/shell/agentRestart'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { Show } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { observation, receipt, recoveryFor, restartFixture, success } from '~/components/shell/agentRestart.test-support'
import { AgentInputQueueSnapshotSchema, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { GatewayRestartOutcome } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { deferred } from '~/test-support/async'
import { AgentRestartDialog } from './AgentRestartDialog'

const rpc = vi.hoisted(() => ({
  inspectAgentRestart: vi.fn(),
  restartAgent: vi.fn(),
  listAgentInputRecoveries: vi.fn(),
  recoverAgentInputProcess: vi.fn(),
  reviewHermesGatewayRestart: vi.fn(),
  restartHermesGateway: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAgent: rpc, workerAgentInput: rpc, workerSystem: rpc }))
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))

const channel = new AbortController().signal
beforeEach(() => {
  vi.resetAllMocks()
  rpc.inspectAgentRestart.mockImplementation(async (_worker, { agentId }) => ({
    snapshot: observation(agentId),
  }))
  rpc.restartAgent.mockResolvedValue(success())
  rpc.listAgentInputRecoveries.mockImplementation(async worker => ({
    targets: (worker === 'a'
      ? ['0', '1']
      : worker === 'b'
        ? ['3']
        : []).map(agentId => ({
      agentId,
      recovery: recoveryFor(agentId),
    })),
  }))
  rpc.recoverAgentInputProcess.mockResolvedValue({
    snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
  })
  rpc.reviewHermesGatewayRestart.mockImplementation(async (worker, request, options) => {
    options.assertBeforeSend(channel)
    return receipt(worker, request.candidateAgentIds, worker, worker === 'a')
  })
  rpc.restartHermesGateway.mockImplementation(async (_worker, _req, options) => {
    options.assertBeforeSend(channel)
    return { outcome: GatewayRestartOutcome.READY }
  })
})

const button = (name: string | RegExp) => screen.getByRole('button', { name })
const click = (name: string | RegExp) => fireEvent.click(button(name))
const choose = (name: RegExp) => fireEvent.click(screen.getByRole('radio', { name }))
const disclosure = () => screen.getByText(/^View Affected/).closest('details')!
function mount(kind: 'process' | 'login' | 'gateway', fixture = restartFixture(kind === 'gateway'
  ? AgentProvider.HERMES
  : AgentProvider.CODEX)) {
  render(() => (
    <Show when={fixture.restart.review()} keyed>
      {(review: RestartReview) => <AgentRestartDialog review={review} />}
    </Show>
  ))
  const review = fixture.open(kind)
  return { ...fixture, review }
}

const intents = [
  ['process', 'Restart Tab', 3],
  ['login', 'Recover Login', 3],
  ['gateway', 'Restart Gateway', 2],
] as const

describe('AgentRestartDialog', () => {
  it.each(intents)('opens %s with a collapsed disclosure, default scope and focus on Cancel', async (kind, primary, radios) => {
    const { review } = mount(kind)
    const titles = { process: 'Restart Agent', login: 'Recover Login', gateway: 'Restart Hermes Gateway' }
    expect(screen.getByRole('heading', { name: titles[kind] })).toBeVisible()
    await waitFor(() => expect(button(primary)).toBeEnabled())
    expect(button('Cancel')).toHaveFocus()
    expect(screen.getAllByRole('radio')).toHaveLength(radios)
    expect(screen.getByRole('radio', { checked: true })).toHaveTextContent(kind === 'gateway'
      ? 'This Worker'
      : 'This tab')
    expect(disclosure()).not.toHaveAttribute('open')
    expect(screen.queryByRole('checkbox')).toBeNull()
    const section = disclosure().closest('section')!
    const footer = button(primary).closest('footer')
    expect(footer?.parentElement).toBe(section.parentElement)
    expect(section.contains(footer)).toBe(false)
    if (kind === 'login') {
      expect(section).toHaveTextContent(/Recovery stops work and subagents/)
      expect(section).toHaveTextContent(/current Codex login/)
      expect(section).toHaveTextContent(/Failed or uncertain inputs won’t be retried/)
    }
    if (kind === 'gateway') {
      expect(section).toHaveTextContent('Shared cleanup on Worker a')
      expect(section).toHaveTextContent('even outside LeapMux')
      expect(section).not.toHaveTextContent('review-a')
      expect(screen.queryByRole('radio', { name: /This tab/ })).toBeNull()
    }
    await fireEvent.keyDown(disclosure().querySelector('summary')!, { key: 'Enter' })
    await click('Cancel')
    await review.submit()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(rpc.restartAgent).not.toHaveBeenCalled()
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
    expect(rpc.restartHermesGateway).not.toHaveBeenCalled()
  })

  it.each(intents)('rejects %s approval during native dismissal', async (kind, primary) => {
    mount(kind)
    await waitFor(() => expect(button(primary)).toBeEnabled())
    const submit = button(primary)
    submit.focus()
    const dialog = screen.getByRole('dialog')
    dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
    expect(dialog).toHaveAttribute('data-closing')
    await fireEvent.click(submit)
    expect(rpc.restartAgent).not.toHaveBeenCalled()
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
    expect(rpc.restartHermesGateway).not.toHaveBeenCalled()
  })

  it('keeps the provider spelling in the restart results heading', async () => {
    const { review } = mount('process')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    await review.submit()
    render(() => <AgentRestartDialog review={review} />)
    expect(screen.getByRole('heading', { name: 'Codex restart results' })).toBeVisible()
  })

  it('updates activity, exclusions and totals without changing the captured origin', async () => {
    rpc.inspectAgentRestart.mockImplementation(async (_worker, { agentId }) => ({
      snapshot: {
        ...observation(agentId),
        turnActive: agentId === '1',
        promptPending: agentId === '3',
        backgroundWork: agentId === '4',
        otherWork: agentId === '5',
      },
    }))
    const fixture = restartFixture()
    fixture.patch('0', { title: '<strong>Test</strong>' })
    fixture.patch('1', { title: '<strong>Test</strong>' })
    const { review } = mount('process', fixture)
    fixture.setFocused('5')
    await waitFor(() => expect(review.check('all').targets).toHaveLength(6))
    expect(screen.getByRole('status')).toHaveTextContent('1 Codex tab on Worker a')
    await choose(/This Worker/)
    expect(button('Stop Work and Restart')).toHaveAttribute('data-variant', 'danger')
    await fireEvent.click(screen.getByText('View Affected Tabs'))
    expect(screen.getAllByRole('checkbox')).toHaveLength(3)
    expect(screen.getByRole('checkbox', { name: /<strong>Test<\/strong> \(0\)/ })).toBeChecked()
    await fireEvent.click(screen.getByRole('checkbox', { name: /Working/ }))
    expect(button('Restart 2 Tabs')).toBeEnabled()
    await choose(/All Workers/)
    expect(disclosure()).toHaveAttribute('open')
    expect(screen.getByRole('status')).toHaveTextContent('6 Codex tabs on 3 Workers')
    expect(screen.getByText(/4 tabs have active work/)).toBeVisible()
    expect(disclosure()).toHaveTextContent(/Waiting for an answer/)
    expect(disclosure()).toHaveTextContent(/Background work/)
    expect(disclosure()).toHaveTextContent(/still has work in progress/)
    for (const box of screen.getAllByRole('checkbox'))
      await fireEvent.click(box)
    expect(button('Restart Tab')).toBeDisabled()
    await choose(/This tab/)
    await click('Restart Tab')
    expect(rpc.restartAgent).toHaveBeenCalledExactlyOnceWith('a', {
      agentId: '0',
      approval: observation('0'),
    }, expect.objectContaining({ retryUnavailable: false }))
  })

  it('explains login eligibility above the scopes and lists only affected tabs in the disclosure', async () => {
    const { review } = mount('login')
    await waitFor(() => expect(review.check('worker').targets).toHaveLength(2))
    await choose(/This Worker/)
    expect(screen.getByText(/Only tabs with login issues are included\./)).toBeVisible()
    const summary = within(disclosure()).getByText('View Affected Tabs')
    await fireEvent.click(summary)
    const list = within(disclosure()).getByRole('list')
    expect(within(list).getAllByRole('checkbox')).toHaveLength(2)
    expect(disclosure().textContent).toBe(`${summary.textContent}${list.textContent}`)
  })

  it('recovers the original login only and keeps the warning until a confirmed response', async () => {
    const pending = deferred<void>()
    rpc.recoverAgentInputProcess.mockImplementation(async () => {
      await pending.promise
      return {
        snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
      }
    })
    const { review, queues } = mount('login')
    await waitFor(() => expect(button('Recover Login')).toBeEnabled())
    await click('Recover Login')
    expect(button('Recover Login')).toBeDisabled()
    expect(button('Cancel')).toBeDisabled()
    review.cancel()
    expect(queues.get('0')?.processRecovery).toBeDefined()
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledExactlyOnceWith('a', {
      agentId: '0',
      recovery: recoveryFor('0'),
    }, expect.anything())
    pending.resolve()
    expect(await screen.findByTestId('input-recovery-result-summary')).toHaveTextContent('Recovered 1 of 1 Codex tab.')
    expect(queues.get('0')?.processRecovery).toBeUndefined()
    expect(button('Done')).toHaveFocus()
    await click('Done')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('gives the reason and one hint for a recovery that no reply confirmed', async () => {
    rpc.recoverAgentInputProcess.mockResolvedValueOnce({})
    mount('login')
    await waitFor(() => expect(button('Recover Login')).toBeEnabled())
    await click('Recover Login')
    expect(await screen.findByTestId('input-recovery-result-summary')).toHaveTextContent('Recovered 0 of 1 Codex tab.')
    expect(screen.getByTestId('input-recovery-results')).toHaveTextContent(/Unconfirmed\s*Recovery could not be confirmed\. Check this tab before trying again\.$/)
  })

  it('announces the only selected login target when the origin was excluded', async () => {
    const release = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    rpc.recoverAgentInputProcess.mockReturnValueOnce(release.promise)
    const { review } = mount('login')
    await waitFor(() => expect(review.check('all').targets).toHaveLength(3))
    await choose(/All Workers/)
    await fireEvent.click(within(disclosure()).getByText('View Affected Tabs'))
    for (const title of ['Tab 0', 'Tab 1']) {
      await fireEvent.click(screen.getByRole('checkbox', {
        name: new RegExp(title),
      }))
    }

    await click('Recover Login')
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledExactlyOnceWith('b', {
      agentId: '3',
      recovery: recoveryFor('3'),
    }, expect.anything())
    expect(screen.getByText(/Recovering login ·/)).toHaveTextContent('Recovering login · Tab 3')

    release.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
    })
    await screen.findByTestId('input-recovery-results')
  })

  it('reports missing recovery replies and independent failures without another approval', async () => {
    const fixture = restartFixture()
    fixture.recovery.recoverTargets = vi.fn(async targets => [
      { status: 'recovered' as const, target: targets[0]! },
      { status: 'failed' as const, target: targets[1]!, message: 'Sign in on Worker a.' },
    ])
    const { review } = mount('login', fixture)
    await waitFor(() => expect(review.check('all').targets).toHaveLength(3))
    await choose(/All Workers/)
    expect(screen.getByTestId('input-recovery-summary')).toHaveTextContent('3 Codex tabs on 2 Workers')
    await click('Recover Login')
    const list = await screen.findByTestId('input-recovery-results')
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    expect(list).toHaveTextContent('Sign in on Worker a.')
    expect(list).toHaveTextContent('Unconfirmed')
    expect(fixture.recovery.recoverTargets).toHaveBeenCalledOnce()
  })

  it('blocks incomplete login scopes until an explicit fresh check', async () => {
    rpc.listAgentInputRecoveries.mockRejectedValueOnce(new Error('offline'))
    const { review, restart } = mount('login')
    await waitFor(() => expect(review.check('all').checking).toBe(false))
    expect(button('Recover Login')).toBeEnabled()
    await choose(/This Worker/)
    expect(button('Recover Login')).toBeDisabled()
    await choose(/All Workers/)
    expect(button('Recover Login')).toBeDisabled()
    await click('Retry Checks')
    expect(restart.review()?.scope()).toBe('tab')
    await waitFor(() => expect(button('Recover Login')).toBeEnabled())
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it('returns focus to the composer trigger after the menu has closed', async () => {
    render(() => (
      <ot-dropdown>
        <button type="button" data-dropdown-trigger="">Composer</button>
        <menu popover="auto"><button type="button" role="menuitem">Restart</button></menu>
      </ot-dropdown>
    ))
    const trigger = screen.getByText('Composer')
    const item = screen.getByText('Restart')
    item.focus()
    const { review } = mount('process')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    await click('Cancel')
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(rpc.restartAgent).not.toHaveBeenCalled()
  })

  it('distinguishes duplicate Worker labels and shows the exact shared cleanup route', async () => {
    const f = restartFixture(AgentProvider.HERMES, 'Mirror')
    const { review } = mount('gateway', f)
    await waitFor(() => expect(review.check('all').targets).toHaveLength(3))
    await choose(/All Workers/)
    expect(screen.getByText(/Shared cleanup/)).toHaveTextContent('Shared cleanup on Mirror (a)')
    await fireEvent.click(screen.getByText('View Affected Gateways'))
    for (const id of ['a', 'b', 'c']) {
      expect(screen.getByRole('checkbox', {
        name: accessible => accessible.includes(`Mirror (${id})`),
      })).toBeChecked()
    }
  })

  it('confirms the disclosed cleanup directly without an agreement checkbox', async () => {
    mount('gateway')
    await waitFor(() => expect(button('Restart Gateway')).toBeEnabled())
    await click('Restart Gateway')
    expect(rpc.restartHermesGateway).toHaveBeenCalledExactlyOnceWith('a', { reviewId: 'review-a' }, expect.objectContaining({ existingOnly: true, retryUnavailable: false }))
    expect(await screen.findByTestId('agent-restart-result-summary')).toHaveTextContent('Gateway ready.')
    expect(rpc.restartAgent).not.toHaveBeenCalled()
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it.each(['gateway', 'process'] as const)('removes a stale %s selection without permitting reuse', async (kind) => {
    const { patch, review } = mount(kind)
    const gateway = kind === 'gateway'
    await waitFor(() => expect(review.check('all').checking).toBe(false))
    await choose(/All Workers/)
    await fireEvent.click(screen.getByText(gateway ? 'View Affected Gateways' : 'View Affected Tabs'))
    const moved = screen.getByRole('checkbox', {
      name: gateway ? /Worker b/ : /Tab 3/,
    })
    patch('3', { tileId: 'moved' })
    expect(review.canSubmit()).toBe(false)
    expect(moved).toBeEnabled()
    await fireEvent.click(moved)
    expect(moved).not.toBeChecked()
    expect(moved).toBeDisabled()
    expect(review.canSubmit()).toBe(true)
    patch('3', { tileId: 'tile' })
    await choose(/This Worker/)
    await choose(/All Workers/)
    const removed = screen.getByRole('checkbox', {
      name: gateway ? /Worker b/ : /Tab 3/,
    })
    expect(removed).not.toBeChecked()
    expect(removed).toBeDisabled()
    const target = review.check().targets.find(t => t.kind === 'gateway'
      ? t.primary.workerId === 'b'
      : t.placement.agentId === '3')!
    review.toggle(target.key)
    expect(review.selected()).not.toContain(target)
    await review.submit()
    if (gateway)
      expect(rpc.restartHermesGateway.mock.calls.map(([worker]) => worker)).toEqual(['a', 'c'])
    else
      expect(rpc.restartAgent.mock.calls.map(([, request]) => request.agentId)).toEqual(['0', '1', '2', '4', '5'])
  })

  it('keeps service exclusions on collapse and updates cleanup before consent', async () => {
    const { review } = mount('gateway')
    await waitFor(() => expect(review.check('all').targets).toHaveLength(3))
    await choose(/All Workers/)
    expect(screen.getByRole('status')).toHaveTextContent('3 gateways selected · 6 profiles')
    const expand = screen.getByText('View Affected Gateways')
    await fireEvent.click(expand)
    const boxes = screen.getAllByRole('checkbox')
    expect(boxes).toHaveLength(3)
    await fireEvent.click(boxes[0]!)
    expect(screen.queryByText(/Shared cleanup/)).toBeNull()
    await fireEvent.click(expand)
    expect(screen.getByRole('status')).toHaveTextContent('2 gateways selected · 4 profiles')
    await click('Restart 2 Gateways')
    expect(await screen.findByRole('button', { name: 'Done' })).toHaveFocus()
    expect(rpc.restartHermesGateway.mock.calls.map(([id]) => id)).toEqual(['b', 'c'])
  })
})
