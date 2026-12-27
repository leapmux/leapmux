// @vitest-environment jsdom
import { fireEvent } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { ChannelError, channelNotOpenError } from '~/lib/channelError'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped, stubFitting, stubRect, unhoverTooltip } from '~/test-support/clipStub'
import { ACTION_TOAST_MS, dismissNotificationToast, NOTIFICATION_TOAST_MS, showInfoToast, showNotificationToast, showStickyWarnToast, showWarningNotificationToast, showWarnToast, showWarnToastUnlessDisconnected, showWarnToastWithLoggedCause } from './Toast'

// The toast host is a runtime global the design system installs; jsdom has no
// such thing, so stand in for it and record what each helper asked for.
const shown: Array<{ el: HTMLElement, duration: number }> = []

beforeEach(() => {
  shown.length = 0
  vi.stubGlobal('ot', {
    toast: {
      // Mirrors @knadh/oat's toastEl: it mounts `el.cloneNode(true)` and
      // returns THAT node, not the one it was handed. Mounting the original
      // instead would let a close button that is inert in a real browser --
      // because cloneNode drops property-assigned handlers -- pass here.
      el: (el: HTMLElement, opts: { duration: number }) => {
        const mounted = el.cloneNode(true) as HTMLElement
        document.body.appendChild(mounted)
        shown.push({ el: mounted, duration: opts.duration })
        return mounted
      },
    },
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  document.body.replaceChildren()
})

describe('showWarnToast', () => {
  it('dismisses itself, because something is still retrying behind it', () => {
    showWarnToast('a transient problem')

    expect(shown).toHaveLength(1)
    expect(shown[0]!.duration).toBe(3000)
    expect(shown[0]!.el.textContent).toContain('a transient problem')
  })
  // The toast shows the message of an Error, and never a string in its place.
  it('accepts no string as the reason', () => {
    // @ts-expect-error `ToastError` refuses a string.
    showWarnToast('Failed to rename the Worker', 'remote rejected')

    expect(shown[0]!.el.textContent).not.toContain('remote rejected')
  })
  it('dismisses a mounted warning when its owner disposes it', () => {
    const dismiss = showWarnToast('Check the selected tab')
    const toast = shown[0]!.el
    expect(toast.isConnected).toBe(true)

    dismiss()
    expect(toast).toHaveAttribute('data-exiting')
    toast.dispatchEvent(new Event('transitionend'))
    expect(toast.isConnected).toBe(false)
  })
})

it('dismisses scoped toasts on abort and releases a completed toast listener', async () => {
  const scope = new AbortController()
  const remove = vi.spyOn(scope.signal, 'removeEventListener')
  const run = vi.fn()
  showInfoToast('Review complete', { label: 'View Results', run }, { signal: scope.signal })
  showWarnToast('The candidate may remain', undefined, { signal: scope.signal })
  shown[1]!.el.setAttribute('data-exiting', '')
  await vi.waitFor(() => expect(remove).toHaveBeenCalledOnce())
  scope.abort()
  expect(shown[0]!.el).toHaveAttribute('data-exiting')
  shown[0]!.el.querySelector<HTMLButtonElement>('[data-toast-action]')!.click()
  expect(run).not.toHaveBeenCalled()
  showWarnToast('Obsolete result', undefined, { signal: scope.signal })
  expect(shown).toHaveLength(2)
})

describe('showInfoToast', () => {
  it('shows the message with no button, and dismisses itself', () => {
    showInfoToast('Saved')

    expect(shown).toHaveLength(1)
    expect(shown[0]!.duration).toBe(3000)
    expect(shown[0]!.el.querySelector('.toast-message')?.textContent).toBe('Saved')
    expect(shown[0]!.el.querySelector('[data-toast-action]')).toBeNull()
  })

  it('breaks a word that is wider than the toast, such as a commit ID', () => {
    showInfoToast(`Branch deleted. The branch pointed at commit ${'a'.repeat(64)}.`)
    expect(shown[0]!.el.querySelector<HTMLElement>('.toast-message')?.style.overflowWrap).toBe('anywhere')
  })

  // The button is wired onto the node that the host mounted: the host shows a
  // copy, and a copy has no listener that was added before it was made.
  it('shows a button that runs its action and dismisses the toast', async () => {
    const run = vi.fn()
    showInfoToast('The browser refused to copy the selection without a click.', { label: 'Copy', run })

    const mounted = shown[0]!.el
    expect(mounted.querySelector('.toast-message')?.textContent).toBe('The browser refused to copy the selection without a click.')
    const actions = mounted.querySelector<HTMLElement>(':scope > .toast-actions')
    expect(actions).not.toBeNull()
    expect(actions?.style.gridColumn).toBe('1 / -1')
    expect(actions?.style.display).toBe('flex')
    expect(actions?.style.justifyContent).toBe('flex-end')
    const button = mounted.querySelector<HTMLButtonElement>('.toast-actions [data-toast-action]')
    expect(button?.textContent).toBe('Copy')
    expect(button?.type).toBe('button')
    expect(button?.classList.contains('outline')).toBe(true)
    expect(button?.classList.contains('small')).toBe(true)
    expect(run).not.toHaveBeenCalled()

    button!.click()
    expect(run).toHaveBeenCalledOnce()
    expect(mounted.getAttribute('data-exiting')).toBe('')
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(mounted.isConnected).toBe(false)
  })

  it('constrains the action button to the toast width with a single-line ellipsis label', () => {
    const run = vi.fn()
    const label = `Open ${'very-long-tab-title-'.repeat(8)}`
    showInfoToast('Done', { label, run })

    const mounted = shown[0]!.el
    const actions = mounted.querySelector<HTMLElement>(':scope > .toast-actions')
    expect(actions?.style.minWidth).toBe('0px')
    expect(actions?.style.maxWidth).toBe('100%')

    const button = mounted.querySelector<HTMLButtonElement>('.toast-actions [data-toast-action]')
    expect(button?.style.maxWidth).toBe('100%')
    expect(button?.style.minWidth).toBe('0px')

    const labelEl = button?.querySelector<HTMLElement>(':scope > .toast-action-label')
    expect(labelEl).not.toBeNull()
    expect(labelEl?.textContent).toBe(label)
    expect(labelEl?.classList.contains(clippedText)).toBe(true)

    // Clicking the inner label span bubbles to the button and runs the action once.
    labelEl!.click()
    expect(run).toHaveBeenCalledOnce()
    expect(mounted.getAttribute('data-exiting')).toBe('')
  })

  it('shows a Tooltip for a clipped action label on hover and focus, stays silent when it fits, and hides on exit', async () => {
    vi.useFakeTimers()
    const originalShowPopover = HTMLElement.prototype.showPopover
    HTMLElement.prototype.showPopover = vi.fn()
    try {
      const label = `Open ${'very-long-tab-title-'.repeat(6)}`
      const run = vi.fn()
      showInfoToast('Done', { label, run })

      const mounted = shown[0]!.el
      const button = mounted.querySelector<HTMLButtonElement>('[data-toast-action]')!
      const labelEl = button.querySelector<HTMLElement>('.toast-action-label')!

      // When the label fits, hovering shows no tooltip.
      stubFitting(button)
      stubFitting(labelEl)
      expect(hoverForTooltip(button)).toBeNull()
      unhoverTooltip(button)

      // When the inner label clips, hovering the button reveals the full label.
      stubRect(button, {
        top: 10,
        left: 10,
        right: 90,
        bottom: 36,
        width: 80,
        height: 26,
      })
      stubClipped(labelEl)
      const hoverTip = hoverForTooltip(button)
      expect(hoverTip).not.toBeNull()
      expect(hoverTip?.textContent).toBe(label)
      expect(button.getAttribute('aria-describedby')).toBe(hoverTip?.id)

      // Leaving dismisses the tooltip.
      unhoverTooltip(button)
      expect(document.querySelector('[role="tooltip"]')).toBeNull()

      // Keyboard focus on the button also reveals the tooltip when clipped.
      fireEvent.focusIn(button)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      const focusTip = document.querySelector<HTMLElement>('[role="tooltip"]')
      expect(focusTip?.textContent).toBe(label)

      // Clicking the button dismisses both the tooltip and the toast.
      button.click()
      expect(document.querySelector('[role="tooltip"]')).toBeNull()
      expect(run).toHaveBeenCalledOnce()

      // Hovering a fading toast cannot open a new tooltip.
      expect(hoverForTooltip(button)).toBeNull()

      // Removing a toast via Oat's own data-exiting + remove() hides any open
      // tooltip and disposes the Solid root cleanly.
      showInfoToast('Auto-dismiss', {
        label,
        run: vi.fn(),
      })
      const second = shown[1]!.el
      const secondBtn = second.querySelector<HTMLButtonElement>('[data-toast-action]')!
      const secondLabel = secondBtn.querySelector<HTMLElement>('.toast-action-label')!
      stubRect(secondBtn, {
        top: 10,
        left: 10,
        right: 90,
        bottom: 36,
        width: 80,
        height: 26,
      })
      stubClipped(secondLabel)
      expect(hoverForTooltip(secondBtn)?.textContent).toBe(label)

      second.setAttribute('data-exiting', '')
      await Promise.resolve()
      expect(document.querySelector('[role="tooltip"]')).toBeNull()

      second.remove()
      await Promise.resolve()
      expect(second.querySelector('[data-toast-action]')).toBeNull()
    }
    finally {
      HTMLElement.prototype.showPopover = originalShowPopover
      vi.useRealTimers()
    }
  })

  // The toast stays on screen while it fades out, and its button with it.
  it('runs its action once, however often the button is clicked', () => {
    const run = vi.fn()
    showInfoToast('Copy failed', { label: 'Copy', run })

    const button = shown[0]!.el.querySelector<HTMLButtonElement>('[data-toast-action]')!
    button.click()
    button.click()
    expect(run).toHaveBeenCalledOnce()
  })

  // The reader must read the message and then reach the button.
  it('stays longer with a button than without one', () => {
    showInfoToast('Copy failed', {
      label: 'Copy',
      run: vi.fn(),
    })

    expect(shown[0]!.duration).toBe(ACTION_TOAST_MS)
    expect(ACTION_TOAST_MS).toBeGreaterThan(3000)
  })

  // Text of the label never becomes markup.
  it('renders the label as text', () => {
    showInfoToast('Done', {
      label: '<b>Open</b>',
      run: vi.fn(),
    })

    const button = shown[0]!.el.querySelector('[data-toast-action]')
    expect(button?.querySelector('b')).toBeNull()
    expect(button?.textContent).toBe('<b>Open</b>')
  })

  // The toast is dismissed before the action runs, so an action that throws
  // still takes its toast away.
  it('dismisses the toast when its action throws', () => {
    const failure = new Error('the clipboard is gone')
    const reported: unknown[] = []
    // A listener of our own takes the error that the click reports, as a page
    // would; it keeps the test runner from counting it as uncaught.
    const onError = (event: ErrorEvent) => {
      reported.push(event.error)
      event.preventDefault()
    }
    window.addEventListener('error', onError)
    try {
      showInfoToast('Copy failed', {
        label: 'Copy',
        run: () => {
          throw failure
        },
      })
      const mounted = shown[0]!.el
      mounted.querySelector<HTMLButtonElement>('[data-toast-action]')!.click()
      expect(reported).toEqual([failure])
      expect(mounted.getAttribute('data-exiting')).toBe('')
    }
    finally {
      window.removeEventListener('error', onError)
    }
  })

  // The close button stays the way out that runs nothing.
  it('runs nothing when the user closes the toast', async () => {
    const run = vi.fn()
    showInfoToast('Done', { label: 'Open', run })

    const mounted = shown[0]!.el
    mounted.querySelector<HTMLButtonElement>('[data-close]')!.click()
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(mounted.isConnected).toBe(false)
    expect(run).not.toHaveBeenCalled()
  })
})

describe('showWarnToastWithLoggedCause', () => {
  // The whole reason it exists: showWarnToast renders err.message, and a
  // transport failure's message names our own plumbing.
  it('renders the caller\'s sentence, not the error\'s', () => {
    showWarnToastWithLoggedCause('Connection to the Worker lost, reconnecting…', new ChannelError('transport', 'channel disconnected'))

    expect(shown).toHaveLength(1)
    expect(shown[0]!.el.textContent).toContain('Connection to the Worker lost')
    expect(shown[0]!.el.textContent).not.toContain('channel disconnected')
  })

  it('dismisses itself, because a redial is still running behind it', () => {
    showWarnToastWithLoggedCause('Connection to the Worker lost, reconnecting…', undefined)

    expect(shown[0]!.duration).toBe(3000)
  })
})

describe('showWarnToastUnlessDisconnected', () => {
  // One dropped socket fails every background load at once. Each one that spoke
  // added another toast, and each read as our own jargon.
  it('says nothing when a dropped link is what failed the operation', () => {
    showWarnToastUnlessDisconnected('Failed to load chat history', channelNotOpenError())
    showWarnToastUnlessDisconnected('Failed to load chat history', new ChannelError('transport', 'channel disconnected'))

    expect(shown).toHaveLength(0)
  })

  // The other half. A worker that answered "no" is not a disconnect, and
  // suppressing that would hide a failure nothing is retrying.
  it('still announces a failure the worker itself reported', () => {
    showWarnToastUnlessDisconnected('Failed to load chat history', new ChannelError('rpc', 'agent not found', { code: 5 }))

    expect(shown).toHaveLength(1)
    expect(shown[0]!.el.textContent).toContain('agent not found')
  })
})

describe('showStickyWarnToast', () => {
  // The one that matters: a terminal close schedules no retry, so a message
  // that expired after three seconds would leave the user with a frozen UI and
  // no explanation of why.
  it('stays until dismissed', () => {
    showStickyWarnToast('this will not fix itself')

    expect(shown).toHaveLength(1)
    expect(shown[0]!.duration).toBe(0)
  })

  // Both of a tab's sockets can be refused by the one hub code path, so the same
  // message can be raised twice for one cause. A second identical sticky toast
  // cannot be dismissed by the same click and reads as two separate faults.
  it('does not stack a second sticky toast while the first is still up', () => {
    showStickyWarnToast('the hub refused this connection')
    showStickyWarnToast('the hub refused this connection')

    expect(shown).toHaveLength(1)
  })

  // The other half, and the reason this dedupe cannot live in a caller: a latch
  // outside the toast never learns the user dismissed it, so it would turn one
  // click into a permanent mute and announce the next real refusal nowhere.
  it('raises the message again once the user has dismissed it', async () => {
    showStickyWarnToast('the hub refused us again')
    shown[0]!.el.querySelector('[data-close]')!.dispatchEvent(new MouseEvent('click'))
    await new Promise(resolve => setTimeout(resolve, 0))

    showStickyWarnToast('the hub refused us again')

    expect(shown).toHaveLength(2)
  })

  // Suppression is per MESSAGE, not "one sticky toast at a time".
  it('still shows a sticky toast whose message differs', () => {
    showStickyWarnToast('your session expired')
    showStickyWarnToast('open in too many places')

    expect(shown).toHaveLength(2)
  })

  // With no auto-dismiss timer, this button is the only way out. It has to be
  // wired onto the node the host actually mounted -- binding it before handing
  // the element over leaves it behind on a copy nobody can click.
  it('dismisses the mounted toast when its close button is clicked', async () => {
    showStickyWarnToast('this will not fix itself')

    const mounted = shown[0]!.el
    expect(mounted.isConnected).toBe(true)

    const close = mounted.querySelector('[data-close]')
    expect(close).not.toBeNull()

    close!.dispatchEvent(new MouseEvent('click'))
    // Marked immediately; removed once the exit transition has had its say.
    expect(mounted.getAttribute('data-exiting')).toBe('')

    await new Promise(resolve => setTimeout(resolve, 0))
    expect(mounted.isConnected).toBe(false)
  })
})

describe('showWarningNotificationToast', () => {
  it('keeps a retry action available and lets it report another failure', () => {
    const retry = vi.fn()
    const content = {
      id: 'pin:workspace',
      title: 'Could not pin this checkout',
      body: 'The Worker is unavailable.',
      sourceTabTitle: undefined,
      destination: { label: 'Retry pin', run: retry },
    }
    retry.mockImplementation(() => showWarningNotificationToast(content))
    showWarningNotificationToast(content)

    const first = shown[0]!
    expect(first.duration).toBe(0)
    expect(first.el.dataset.variant).toBe('danger')
    expect(first.el.dataset.notificationId).toBe(content.id)
    const action = first.el.querySelector<HTMLButtonElement>('[data-toast-action]')!
    action.click()
    action.click()

    expect(retry).toHaveBeenCalledOnce()
    expect(first.el).toHaveAttribute('data-exiting')
    expect(shown).toHaveLength(2)
    expect(shown[1]!.duration).toBe(0)
  })

  it('calls onDismiss once when clicking [data-close], and skips it on action or programmatic dismiss', () => {
    const onDismiss = vi.fn()
    const run = vi.fn()
    showWarningNotificationToast({
      id: 'warn-1',
      title: 'Worker disconnected',
      body: '',
      sourceTabTitle: undefined,
      destination: { label: 'Retry', run },
      onDismiss,
    })

    const closeBtn = shown[0]!.el.querySelector<HTMLButtonElement>('[data-close]')!
    closeBtn.click()
    closeBtn.click()
    expect(onDismiss).toHaveBeenCalledOnce()
    expect(run).not.toHaveBeenCalled()

    const onDismissAction = vi.fn()
    showWarningNotificationToast({
      id: 'warn-2',
      title: 'Worker disconnected',
      body: '',
      sourceTabTitle: undefined,
      destination: { label: 'Retry', run },
      onDismiss: onDismissAction,
    })
    shown[1]!.el.querySelector<HTMLButtonElement>('[data-toast-action]')!.click()
    expect(run).toHaveBeenCalledOnce()
    expect(onDismissAction).not.toHaveBeenCalled()

    const onDismissProgrammatic = vi.fn()
    showWarningNotificationToast({
      id: 'warn-3',
      title: 'Worker disconnected',
      body: '',
      sourceTabTitle: undefined,
      onDismiss: onDismissProgrammatic,
    })
    dismissNotificationToast('warn-3')
    expect(onDismissProgrammatic).not.toHaveBeenCalled()
  })
})

describe('showNotificationToast', () => {
  it('shows the title, the body and the tab that sent it', () => {
    showNotificationToast({ title: 'Build failed', body: 'error: 3 tests failed\nFAIL ./cli', sourceTabTitle: 'Builder' })

    expect(shown).toHaveLength(1)
    const el = shown[0]!.el
    expect(el.querySelector('.toast-title')?.textContent).toBe('Build failed')
    expect(el.querySelector('.toast-body')?.textContent).toBe('error: 3 tests failed\nFAIL ./cli')
    const source = el.querySelector<HTMLElement>('.toast-source')
    expect(source?.textContent).toBe('From Builder')
    expect(source?.style.overflowWrap).toBe('anywhere')
  })

  // Text from a process must never become markup.
  it('renders every part as text', () => {
    showNotificationToast({ title: '<b>bold</b>', body: '<img src=x onerror=alert(1)>', sourceTabTitle: '<i>tab</i>' })

    const el = shown[0]!.el
    expect(el.querySelector('b, img, i')).toBeNull()
    expect(el.querySelector('.toast-title')?.textContent).toBe('<b>bold</b>')
  })

  it('leaves out an empty body and an unknown source', () => {
    showNotificationToast({ title: 'Deploy started', body: '', sourceTabTitle: undefined })

    const el = shown[0]!.el
    expect(el.querySelector('.toast-title')?.textContent).toBe('Deploy started')
    expect(el.querySelector('.toast-body')).toBeNull()
    expect(el.querySelector('.toast-source')).toBeNull()
  })

  // Long enough to notice from another window, and not sticky: a script that
  // notifies in a loop must not bury the screen in toasts that need a click.
  it('outlasts an ordinary toast and dismisses itself', () => {
    showNotificationToast({ title: 'Done', body: '', sourceTabTitle: undefined })

    expect(shown[0]!.duration).toBe(NOTIFICATION_TOAST_MS)
    expect(NOTIFICATION_TOAST_MS).toBeGreaterThan(3000)
  })

  it('stacks two notifications with the same title', () => {
    showNotificationToast({ title: 'Done', body: '', sourceTabTitle: undefined })
    showNotificationToast({ title: 'Done', body: '', sourceTabTitle: undefined })

    expect(shown).toHaveLength(2)
  })

  it('opens its destination and dismisses only the requested notification', () => {
    vi.useFakeTimers()
    try {
      const run = vi.fn()
      const notice = { title: 'Ready', body: '', sourceTabTitle: undefined }
      showNotificationToast({
        ...notice,
        id: 'first',
        destination: { label: 'Open Build', run },
      })
      showNotificationToast({ ...notice, id: 'second' })
      showNotificationToast({ ...notice, id: 'third' })
      const first = shown[0]!.el
      const openButton = first.querySelector<HTMLButtonElement>('[data-toast-action]')
      expect(openButton?.textContent).toBe('Open Build')
      expect(shown[1]!.el.querySelector('[data-toast-action]')).toBeNull()
      openButton?.click()
      expect(run).toHaveBeenCalledOnce()
      dismissNotificationToast('second')
      vi.runAllTimers()
      expect(first.isConnected).toBe(false)
      expect(shown[1]!.el.isConnected).toBe(false)
      expect(shown[2]!.el.isConnected).toBe(true)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('calls onDismiss once when clicking [data-close], and skips it on action or programmatic dismiss', () => {
    const onDismiss = vi.fn()
    const run = vi.fn()
    showNotificationToast({
      id: 'notice-1',
      title: 'Build ready',
      body: '',
      sourceTabTitle: undefined,
      destination: { label: 'Open Build', run },
      onDismiss,
    })

    const closeBtn = shown[0]!.el.querySelector<HTMLButtonElement>('[data-close]')!
    closeBtn.click()
    closeBtn.click()
    expect(onDismiss).toHaveBeenCalledOnce()
    expect(run).not.toHaveBeenCalled()

    const onDismissAction = vi.fn()
    showNotificationToast({
      id: 'notice-2',
      title: 'Build ready',
      body: '',
      sourceTabTitle: undefined,
      destination: { label: 'Open Build', run },
      onDismiss: onDismissAction,
    })
    shown[1]!.el.querySelector<HTMLButtonElement>('[data-toast-action]')!.click()
    expect(run).toHaveBeenCalledOnce()
    expect(onDismissAction).not.toHaveBeenCalled()

    const onDismissProgrammatic = vi.fn()
    showNotificationToast({
      id: 'notice-3',
      title: 'Build ready',
      body: '',
      sourceTabTitle: undefined,
      onDismiss: onDismissProgrammatic,
    })
    dismissNotificationToast('notice-3')
    expect(onDismissProgrammatic).not.toHaveBeenCalled()
  })
})

// Everything above stubs the toast host, so it pins what OUR code asks for and
// nothing about what the host does with it. This pins the third-party behaviour
// the sticky helper is built on: oat reads its duration through a destructuring
// default (`duration = 4000`), which fires only for `undefined`, so a 0 survives
// and its `if (duration > 0)` skips the dismiss timer entirely.
//
// Nothing in oat's README promises that. A release that switched to
// `options.duration || 4000` would give every terminal-close toast a
// four-second life -- the one message a user needs, because a fatal close
// schedules no retry -- and every stubbed test above would stay green.
describe('oat treats a zero duration as sticky', () => {
  beforeEach(() => {
    // jsdom implements neither popover method; oat's container calls both.
    for (const name of ['showPopover', 'hidePopover'] as const) {
      if (typeof HTMLElement.prototype[name] !== 'function') {
        Object.defineProperty(HTMLElement.prototype, name, {
          configurable: true,
          value() {},
        })
      }
    }
  })

  it('keeps a zero-duration toast and expires a positive-duration one', async () => {
    // Imported before the clock is faked: a dynamic import needs real timers.
    const { toastEl } = await import('@knadh/oat/js/toast.js')

    vi.useFakeTimers()
    try {
      const sticky = document.createElement('output')
      sticky.textContent = 'stays'
      const mountedSticky = toastEl(sticky, { placement: 'bottom-right', duration: 0 })

      const transient = document.createElement('output')
      transient.textContent = 'goes'
      const mountedTransient = toastEl(transient, { placement: 'bottom-right', duration: 50 })

      expect(mountedSticky?.isConnected).toBe(true)
      expect(mountedTransient?.isConnected).toBe(true)

      // Far past oat's own 4000 ms default, which is the value a regression
      // would substitute for the 0. Waiting a few milliseconds instead would
      // pass whether 0 meant "no timer" or "four seconds", which is exactly the
      // distinction this test exists to make.
      await vi.advanceTimersByTimeAsync(30_000)

      expect(mountedTransient?.isConnected).toBe(false)
      expect(mountedSticky?.isConnected).toBe(true)
    }
    finally {
      vi.useRealTimers()
    }
  })
})

// The design system installs `window.ot` during startup, so a toast raised
// before that runs finds no host. Every helper in this module is already
// reporting a failure, and a throw here would take down the handler that was
// explaining the first one -- `~/lib/clipboard` announces an unreachable
// clipboard from inside a click handler, which is exactly that shape.
describe('a missing toast host', () => {
  it('drops the message instead of throwing', () => {
    vi.stubGlobal('ot', undefined)

    expect(() => showWarnToast('a problem nobody will see')).not.toThrow()
    expect(shown).toHaveLength(0)
  })
})

describe('showInfoToast dismiss handle and options', () => {
  it('returns a dismiss handle, respects custom durationMs, ignores fading close clicks, and does not run onDismiss on action click', () => {
    const run = vi.fn()
    const onDismiss = vi.fn()
    const dismiss = showInfoToast('Draft discarded', { label: 'Undo', run }, { durationMs: 5000, onDismiss })

    expect(shown).toHaveLength(1)
    expect(shown[0]!.duration).toBe(5000)

    // Clicking action runs action.run() and marks exiting without firing onDismiss.
    const actionBtn = shown[0]!.el.querySelector<HTMLButtonElement>('[data-toast-action]')!
    actionBtn.click()
    expect(run).toHaveBeenCalledOnce()
    expect(onDismiss).not.toHaveBeenCalled()

    // Clicking [data-close] on a fading toast must be ignored.
    const closeBtn = shown[0]!.el.querySelector<HTMLButtonElement>('[data-close]')!
    closeBtn.click()
    expect(onDismiss).not.toHaveBeenCalled()

    // Clicking [data-close] on an active toast fires onDismiss once.
    const onDismiss2 = vi.fn()
    showInfoToast('Draft discarded', {
      label: 'Undo',
      run: vi.fn(),
    }, { durationMs: 5000, onDismiss: onDismiss2 })
    const closeBtn2 = shown[1]!.el.querySelector<HTMLButtonElement>('[data-close]')!
    closeBtn2.click()
    closeBtn2.click()
    expect(onDismiss2).toHaveBeenCalledOnce()

    // Returned dismiss() marks an active toast exiting without firing onDismiss.
    const onDismiss3 = vi.fn()
    const dismiss3 = showInfoToast('Draft discarded', {
      label: 'Undo',
      run: vi.fn(),
    }, { durationMs: 5000, onDismiss: onDismiss3 })
    dismiss3()
    expect(shown[2]!.el).toHaveAttribute('data-exiting')
    expect(onDismiss3).not.toHaveBeenCalled()

    // Missing window.ot returns a safe no-op handle.
    vi.stubGlobal('ot', undefined)
    const noop = showInfoToast('Missing host')
    expect(() => noop()).not.toThrow()
    expect(() => dismiss()).not.toThrow()
  })
})
