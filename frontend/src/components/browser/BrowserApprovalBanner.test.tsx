import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserApprovalBannerProps } from './BrowserApprovalBanner'
import type { BrowserApproval } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { BrowserApprovalDecision, BrowserApprovalKind, BrowserApprovalSchema } from '~/generated/proto/leapmux/v1/browser_pb'

const toasts = vi.hoisted(() => ({
  showWarnToast: vi.fn(),
}))
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  ...toasts,
}))

const { BrowserApprovalBanner, hostOfOrigin } = await import('./BrowserApprovalBanner')
const { spinner } = await import('~/styles/animations.css')

afterEach(() => {
  vi.clearAllMocks()
})

/** The buttons of `alert` that show the spinner, by their label. */
function spinningButtons(alert: HTMLElement): string[] {
  return within(alert).getAllByRole('button').filter(button => button.querySelector(`.${spinner}`) !== null).map(button => button.textContent ?? '')
}

describe('hostOfOrigin', () => {
  it('names a site by its host, with a port that is not the default', () => {
    expect(hostOfOrigin('http://localhost:5173')).toBe('localhost:5173')
    expect(hostOfOrigin('https://github.com')).toBe('github.com')
    expect(hostOfOrigin('https://github.com:443')).toBe('github.com')
  })

  it('names the origin itself when it does not parse', () => {
    expect(hostOfOrigin('not a url')).toBe('not a url')
    expect(hostOfOrigin('')).toBe('')
  })

  it('names the origin itself when it parses with no host', () => {
    expect(hostOfOrigin('file:///tmp/report.html')).toBe('file:///tmp/report.html')
  })
})

function approval(init: MessageInitShape<typeof BrowserApprovalSchema>): BrowserApproval {
  return create(BrowserApprovalSchema, init)
}

const ORIGIN_WRITE = approval({
  approvalId: 'approval-1',
  kind: BrowserApprovalKind.ORIGIN_WRITE,
  agentId: 'agent-1',
  origin: 'https://github.com',
  summary: 'click button "Create pull request"',
})

const OPEN = approval({
  approvalId: 'approval-2',
  kind: BrowserApprovalKind.OPEN,
  agentId: 'agent-1',
  summary: 'use this browser tab',
})

function renderBanner(overrides: Partial<BrowserApprovalBannerProps> = {}) {
  const props: BrowserApprovalBannerProps = {
    approvals: [ORIGIN_WRITE],
    agentName: id => id === 'agent-1'
      ? 'Claude Code · fix-auth'
      : undefined,
    disabledReason: undefined,
    onAnswer: vi.fn(async () => {}),
    ...overrides,
  }
  render(() => <BrowserApprovalBanner {...props} />)
  return props
}

/** The alert of one approval. */
function alertOf(approvalId: string): HTMLElement {
  const found = screen.getAllByTestId('browser-approval').find(el => el.dataset.approvalId === approvalId)
  if (!found)
    throw new Error(`no alert for ${approvalId}`)
  return found
}

describe('BrowserApprovalBanner', () => {
  it('states who asks to act on which site, and what waits', () => {
    renderBanner()
    const alert = alertOf('approval-1')
    expect(alert).toHaveAttribute('role', 'alert')
    expect(alert).toHaveAttribute('data-kind', 'origin-write')
    expect(within(alert).getByTestId('browser-approval-title')).toHaveTextContent('Claude Code · fix-auth wants to act on github.com (outside the app)')
    expect(within(alert).getByTestId('browser-approval-summary')).toHaveTextContent('click button "Create pull request"')
  })

  it('explains what a one-time approval covers', () => {
    renderBanner()
    expect(within(alertOf('approval-1')).getByText('Allow once approves this action on https://github.com. The element shown may change.')).toBeInTheDocument()
  })

  it.each([
    ['browser-approval-deny', 'Deny', BrowserApprovalDecision.DENY],
    ['browser-approval-allow-once', 'Allow once', BrowserApprovalDecision.ALLOW_ONCE],
    ['browser-approval-allow-origin', 'Allow github.com', BrowserApprovalDecision.ALLOW_ORIGIN],
  ])('answers an origin approval with %s', (testId, label, decision) => {
    const props = renderBanner()
    const button = within(alertOf('approval-1')).getByTestId(testId)
    expect(button).toHaveTextContent(label)
    fireEvent.click(button)
    expect(props.onAnswer).toHaveBeenCalledExactlyOnceWith('approval-1', decision)
  })

  it('offers only Deny and Allow for an agent\'s first call under Ask', () => {
    const props = renderBanner({
      approvals: [OPEN],
    })
    const alert = alertOf('approval-2')
    expect(alert).toHaveAttribute('data-kind', 'open')
    expect(within(alert).getByTestId('browser-approval-title')).toHaveTextContent('Claude Code · fix-auth wants to use this browser')
    expect(within(alert).getAllByRole('button').map(button => button.textContent)).toEqual(['Deny', 'Allow'])

    fireEvent.click(within(alert).getByTestId('browser-approval-allow'))
    expect(props.onAnswer).toHaveBeenCalledExactlyOnceWith('approval-2', BrowserApprovalDecision.ALLOW_ONCE)
  })

  it('denies an agent\'s first call under Ask', () => {
    const props = renderBanner({
      approvals: [OPEN],
    })
    fireEvent.click(within(alertOf('approval-2')).getByTestId('browser-approval-deny'))
    expect(props.onAnswer).toHaveBeenCalledExactlyOnceWith('approval-2', BrowserApprovalDecision.DENY)
  })

  it('lists every approval that waits, each with its own answers', () => {
    const props = renderBanner({
      approvals: [ORIGIN_WRITE, OPEN],
    })
    expect(screen.getAllByTestId('browser-approval')).toHaveLength(2)
    fireEvent.click(within(alertOf('approval-2')).getByTestId('browser-approval-deny'))
    expect(props.onAnswer).toHaveBeenCalledExactlyOnceWith('approval-2', BrowserApprovalDecision.DENY)
  })

  it('names an agent that this client does not know as an agent', () => {
    renderBanner({
      approvals: [
        approval({ ...ORIGIN_WRITE, agentId: 'unknown' }),
      ],
    })
    expect(screen.getByTestId('browser-approval-title')).toHaveTextContent('An agent wants to act on github.com (outside the app)')
  })

  it('offers no site to allow for a frame whose site is unknown', () => {
    const props = renderBanner({
      approvals: [
        approval({ ...ORIGIN_WRITE, origin: '' }),
      ],
    })
    const alert = alertOf('approval-1')
    expect(within(alert).getByTestId('browser-approval-title')).toHaveTextContent('Claude Code · fix-auth wants to act on a frame whose site is unknown')
    expect(within(alert).getAllByRole('button').map(button => button.textContent)).toEqual(['Deny', 'Allow once'])

    fireEvent.click(within(alert).getByTestId('browser-approval-allow-once'))
    expect(props.onAnswer).toHaveBeenCalledExactlyOnceWith('approval-1', BrowserApprovalDecision.ALLOW_ONCE)
  })

  it('names the origin itself when it has no host', () => {
    renderBanner({
      approvals: [
        approval({ ...ORIGIN_WRITE, origin: 'not a url' }),
      ],
    })
    expect(screen.getByTestId('browser-approval-allow-origin')).toHaveTextContent('Allow not a url')
  })

  it('omits the summary line when the approval states none', () => {
    renderBanner({
      approvals: [
        approval({ ...ORIGIN_WRITE, summary: '' }),
      ],
    })
    expect(screen.queryByTestId('browser-approval-summary')).toBeNull()
  })

  it('shows nothing while no approval waits', () => {
    renderBanner({ approvals: [] })
    expect(screen.queryByTestId('browser-approval')).toBeNull()
  })

  it('disables every answer with its reason in an archived workspace', () => {
    const props = renderBanner({ disabledReason: 'This workspace is archived.' })
    for (const button of within(alertOf('approval-1')).getAllByRole('button')) {
      expect(button).toBeDisabled()
      expect(button).not.toHaveAttribute('title')
      expect(document.getElementById(button.getAttribute('aria-describedby')!)?.textContent).toBe('This workspace is archived.')
    }
    fireEvent.click(screen.getByTestId('browser-approval-deny'))
    expect(props.onAnswer).not.toHaveBeenCalled()
  })

  it('describes no reason on an answer that can act', () => {
    renderBanner()
    for (const button of within(alertOf('approval-1')).getAllByRole('button'))
      expect(button).not.toHaveAttribute('aria-describedby')
  })

  it('shows the spinner in the answer on its way only', () => {
    renderBanner({
      onAnswer: vi.fn(() => new Promise<void>(() => {})),
    })
    const alert = alertOf('approval-1')
    expect(spinningButtons(alert)).toEqual([])
    fireEvent.click(within(alert).getByTestId('browser-approval-allow-origin'))
    expect(spinningButtons(alert)).toEqual(['Allow github.com'])
    for (const button of within(alert).getAllByRole('button'))
      expect(button).toBeDisabled()
  })

  // Alerts are keyed by approval id, so a state that drops another approval
  // keeps this alert, and the answer on its way with it.
  it('keeps the answer on its way for one approval when another approval leaves', () => {
    const onAnswer = vi.fn<BrowserApprovalBannerProps['onAnswer']>(() => new Promise<void>(() => {}))
    const [approvals, setApprovals] = createSignal<readonly BrowserApproval[]>([ORIGIN_WRITE, OPEN])
    render(() => (
      <BrowserApprovalBanner
        approvals={approvals()}
        agentName={() => 'Claude Code'}
        disabledReason={undefined}
        onAnswer={onAnswer}
      />
    ))
    const alert = alertOf('approval-1')
    fireEvent.click(within(alert).getByTestId('browser-approval-deny'))

    setApprovals([
      approval({ ...ORIGIN_WRITE }),
    ])
    expect(screen.getAllByTestId('browser-approval')).toHaveLength(1)
    expect(alertOf('approval-1')).toBe(alert)
    expect(spinningButtons(alert)).toEqual(['Deny'])
    fireEvent.click(within(alert).getByTestId('browser-approval-allow-once'))
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith('approval-1', BrowserApprovalDecision.DENY)
  })

  // A second click while the first answer travels, or after the Worker took
  // it, sends nothing: the alert leaves only with the state that drops the
  // approval. A state event that arrives meanwhile keeps the alert waiting.
  it('sends one answer, across a new state with the same approval, until the state drops it', async () => {
    let resolve!: () => void
    const onAnswer = vi.fn(() => new Promise<void>((done) => {
      resolve = done
    }))
    const [approvals, setApprovals] = createSignal<readonly BrowserApproval[]>([ORIGIN_WRITE])
    render(() => (
      <BrowserApprovalBanner
        approvals={approvals()}
        agentName={() => 'Claude Code'}
        disabledReason={undefined}
        onAnswer={onAnswer}
      />
    ))
    fireEvent.click(screen.getByTestId('browser-approval-allow-once'))
    setApprovals([
      approval({ ...ORIGIN_WRITE }),
    ])
    expect(screen.getByTestId('browser-approval-deny')).toBeDisabled()
    fireEvent.click(screen.getByTestId('browser-approval-deny'))
    expect(onAnswer).toHaveBeenCalledOnce()

    resolve()
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByTestId('browser-approval-deny')).toBeDisabled()
    fireEvent.click(screen.getByTestId('browser-approval-deny'))
    expect(onAnswer).toHaveBeenCalledOnce()

    setApprovals([])
    expect(screen.queryByTestId('browser-approval')).toBeNull()
  })

  it('warns when the Worker refuses the answer, and lets the user answer again', async () => {
    const onAnswer = vi.fn<BrowserApprovalBannerProps['onAnswer']>(async () => {
      throw new Error('the approval is gone')
    })
    renderBanner({ onAnswer })
    fireEvent.click(screen.getByTestId('browser-approval-allow-once'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot answer the approval', expect.any(Error)))
    expect(screen.getByTestId('browser-approval-allow-once')).toBeEnabled()
    expect(spinningButtons(alertOf('approval-1'))).toEqual([])

    fireEvent.click(screen.getByTestId('browser-approval-deny'))
    expect(onAnswer).toHaveBeenCalledTimes(2)
    expect(onAnswer).toHaveBeenLastCalledWith('approval-1', BrowserApprovalDecision.DENY)
  })
})
