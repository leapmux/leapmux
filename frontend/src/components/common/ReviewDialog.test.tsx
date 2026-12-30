import type { ReviewButton, ReviewDialogProps } from './ReviewDialog'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SETTLE_MS } from '~/lib/settling'
import { ReviewDialog } from './ReviewDialog'

const settle = (ms = SETTLE_MS) => vi.advanceTimersByTimeAsync(ms)

interface Setup extends Partial<Omit<ReviewDialogProps, 'buttons'>> {
  /** What differs from the two usual answers. */
  deny?: Partial<ReviewButton>
  allow?: Partial<ReviewButton>
}

function open(init: Setup = {}) {
  const [props, setProps] = createSignal(init)
  const spies = { onAllow: vi.fn(), onDeny: vi.fn(), onChoose: vi.fn(), onClose: vi.fn() }
  const usual = (): ReviewButton[] => [
    { id: 'deny', label: 'Deny', look: 'danger', onPress: spies.onDeny, ...props().deny },
    {
      id: 'allow',
      label: 'Allow',
      hint: 'Allow only this request',
      onPress: spies.onAllow,
      choices: [{ 'label': 'For This Workspace', 'aria-description': 'The repository keeps its entry', 'onChoose': spies.onChoose }],
      ...props().allow,
    },
  ]
  render(() => (
    <ReviewDialog
      title="Approve Bash"
      source="Token store, in Checkout"
      askedAt={0}
      subject="ls"
      busy={undefined}
      testId="review"
      onClose={spies.onClose}
      {...props()}
      buttons={usual()}
    >
      {props().children ?? <p>ls</p>}
    </ReviewDialog>
  ))
  return { ...spies, change: (next: Setup) => setProps({ ...props(), ...next }) }
}

const footer = () => screen.getByTestId('review').querySelector('footer')!
const button = (name: string) => within(footer()).getByRole('button', { name })
const buttons = () => [...footer().querySelectorAll('button')].map(each => each.getAttribute('aria-label') ?? each.textContent)

describe('ReviewDialog', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('has the source, the content, and the main answer last', async () => {
    open({ reason: 'It writes outside of the project.', aside: <button type="button">Edit…</button> })
    expect(screen.getByRole('heading')).toHaveTextContent('Approve Bash')
    expect(screen.getByText('Token store, in Checkout')).toBeInTheDocument()
    expect(screen.getByTestId('review-reason')).toHaveTextContent('Why it asks: It writes outside of the project.')
    expect(buttons()).toEqual(['Edit…', 'Deny', 'Allow', 'More Ways to Allow', 'For This Workspace'])
    expect(button('Deny')).toHaveAttribute('data-variant', 'danger')
  })

  it('shows a hidden character of the reason', () => {
    open({ reason: 'It reads \u202Etxt.exe' })
    expect(screen.getByTestId('review-reason')).toHaveTextContent('Why it asks: It reads \\u{202e}txt.exe')
  })

  it('shows no reason and no menu without them', () => {
    open({ allow: { choices: [] }, deny: { label: 'Keep', look: 'outline' } })
    expect(screen.queryByTestId('review-reason')).toBeNull()
    expect(buttons()).toEqual(['Keep', 'Allow'])
    expect(button('Keep')).not.toHaveAttribute('data-variant')
  })

  it('gives each answer to its own handler', async () => {
    const { onAllow, onDeny, onChoose } = open()
    await settle()
    fireEvent.click(button('Deny'))
    fireEvent.click(button('Allow'))
    fireEvent.click(button('More Ways to Allow'))
    fireEvent.click(within(footer()).getByText('For This Workspace'))
    for (const handler of [onDeny, onAllow, onChoose])
      expect(handler).toHaveBeenCalledOnce()
    expect(onAllow).toHaveBeenCalledWith(button('Allow'))
  })

  it('answers nothing for a moment at the start and after each change of the content', async () => {
    const { onAllow, onDeny, onChoose, change } = open()
    const press = () => {
      fireEvent.click(button('Allow'))
      fireEvent.click(button('Deny'))
      fireEvent.click(within(footer()).getByText('For This Workspace'))
    }
    press()
    await settle()
    change({ subject: 'rm x' })
    expect(button('Allow')).toHaveAttribute('aria-disabled', 'true')
    press()
    await settle(SETTLE_MS - 1)
    press()
    for (const handler of [onAllow, onDeny, onChoose])
      expect(handler).not.toHaveBeenCalled()
    await settle(1)
    change({ subject: 'rm x' })
    fireEvent.click(button('Allow'))
    expect(onAllow, 'the same content again changes nothing').toHaveBeenCalledOnce()
  })

  it('answers nothing while its content loads, and for a moment after that', async () => {
    const { onAllow, onDeny, change } = open({ isLoading: true })
    await settle(SETTLE_MS * 3)
    fireEvent.click(button('Allow'))
    change({ isLoading: false })
    fireEvent.click(button('Allow'))
    fireEvent.click(button('Deny'))
    await settle(SETTLE_MS - 1)
    fireEvent.click(button('Allow'))
    expect(onAllow).not.toHaveBeenCalled()
    expect(onDeny).not.toHaveBeenCalled()
    await settle(1)
    fireEvent.click(button('Allow'))
    expect(onAllow).toHaveBeenCalledOnce()
  })

  // The answer closes the dialog, and the focus goes back to a button that can answer the next question by then.
  it.each(['Allow', 'Deny', 'Close', 'Open Chat'])('stops a held Enter on %s after the first press', async (name) => {
    open({ children: <button type="button">Open Chat</button> })
    await settle()
    const next = render(() => <button type="button">Next</button>).getByRole('button', { name: 'Next' })
    expect(fireEvent.keyDown(within(screen.getByTestId('review')).getByRole('button', { name }), { key: 'Enter' }), 'the first press answers').toBe(true)
    expect(fireEvent.keyDown(next, { key: 'Enter', repeat: true })).toBe(false)
    fireEvent.keyUp(next, { key: 'Enter' })
    expect(fireEvent.keyDown(next, { key: 'Enter' })).toBe(true)
  })

  it('lets a held Enter make several lines in a field', () => {
    open({ children: <textarea aria-label="Text" /> })
    const field = screen.getByRole('textbox')
    fireEvent.keyDown(field, { key: 'Enter' })
    expect(fireEvent.keyDown(field, { key: 'Enter', repeat: true })).toBe(true)
  })

  it('turns both halves of the approval off when nobody can approve', async () => {
    const { onAllow } = open({ allow: { refusal: 'It does not fit.' } })
    await settle()
    for (const name of ['Allow', 'More Ways to Allow']) {
      expect(button(name)).toBeDisabled()
      expect(button(name)).toHaveAccessibleDescription('It does not fit.')
    }
    expect(button('Deny')).toBeEnabled()
    fireEvent.click(button('Allow'))
    expect(onAllow).not.toHaveBeenCalled()
  })

  it('shows a circle in the pressed button, and turns the others off', () => {
    open({ busy: 'deny' })
    expect(within(button('Deny')).getByText('Deny')).toHaveStyle({ visibility: 'hidden' })
    for (const name of ['Deny', 'Allow', 'More Ways to Allow'])
      expect(button(name)).toBeDisabled()
  })

  it('has as many buttons as its owner gives, and keeps the focus on the one whose label changes', async () => {
    const press = vi.fn()
    const [paused, setPaused] = createSignal(false)
    render(() => (
      <ReviewDialog
        title="New Automation: Disk space"
        source="PKCE verifier created it."
        askedAt={0}
        subject="df"
        busy={undefined}
        testId="review"
        onClose={() => {}}
        buttons={[
          { id: 'delete', label: 'Delete', look: 'danger', onPress: () => press('delete') },
          { id: 'state', label: paused() ? 'Resume' : 'Pause', look: 'outline', onPress: () => press('state') },
          { id: 'dismiss', label: 'Dismiss', onPress: () => press('dismiss') },
        ]}
      >
        <p>df</p>
      </ReviewDialog>
    ))
    await settle()
    expect(buttons()).toEqual(['Delete', 'Pause', 'Dismiss'])
    expect(['Delete', 'Pause', 'Dismiss'].map(name => button(name).className)).toEqual(['outline', 'outline', ''])
    button('Pause').focus()
    setPaused(true)
    expect(button('Resume')).toHaveFocus()
    fireEvent.click(button('Resume'))
    fireEvent.click(button('Dismiss'))
    expect(press.mock.calls).toEqual([['state'], ['dismiss']])
  })

  it('answers nothing for a moment after a button comes or goes, because the others move', async () => {
    const onAllow = vi.fn()
    const [withDeny, setWithDeny] = createSignal(true)
    render(() => (
      <ReviewDialog
        title="Changes"
        source=""
        askedAt={0}
        subject="same"
        busy={undefined}
        testId="review"
        onClose={() => {}}
        buttons={[...(withDeny() ? [{ id: 'deny', label: 'Deny', look: 'danger' as const, onPress: () => {} }] : []), { id: 'allow', label: 'Allow', onPress: onAllow }]}
      >
        <p>same</p>
      </ReviewDialog>
    ))
    await settle()
    setWithDeny(false)
    fireEvent.click(button('Allow'))
    expect(onAllow).not.toHaveBeenCalled()
    await settle()
    fireEvent.click(button('Allow'))
    expect(onAllow).toHaveBeenCalledOnce()
  })

  it('offers only Close when nobody waits for an answer any more', async () => {
    const { onClose, change } = open()
    change({ over: 'Somebody answered it.' })
    expect(screen.getByRole('alert')).toHaveTextContent('Somebody answered it.')
    expect(screen.getByText('ls'), 'the content stays').toBeInTheDocument()
    expect(buttons()).toEqual(['Close'])
    fireEvent.click(button('Close'))
    expect(onClose).toHaveBeenCalledOnce()
  })
})
