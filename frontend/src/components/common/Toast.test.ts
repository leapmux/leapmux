// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ChannelError, channelNotOpenError } from '~/lib/channelError'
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

describe('showInfoToast', () => {
  it('shows the message with no button, and dismisses itself', () => {
    showInfoToast('Saved')

    expect(shown).toHaveLength(1)
    expect(shown[0]!.duration).toBe(3000)
    expect(shown[0]!.el.querySelector('.toast-message')?.textContent).toBe('Saved')
    expect(shown[0]!.el.querySelector('[data-toast-action]')).toBeNull()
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
    const button = mounted.querySelector<HTMLButtonElement>('.toast-actions > [data-toast-action]')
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
    showWarnToastWithLoggedCause('Connection to worker lost, reconnecting\u2026', new ChannelError('transport', 'channel disconnected'))

    expect(shown).toHaveLength(1)
    expect(shown[0]!.el.textContent).toContain('Connection to worker lost')
    expect(shown[0]!.el.textContent).not.toContain('channel disconnected')
  })

  it('dismisses itself, because a redial is still running behind it', () => {
    showWarnToastWithLoggedCause('Connection to worker lost, reconnecting\u2026', undefined)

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
    expect(el.querySelector('.toast-source')?.textContent).toBe('From Builder')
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
