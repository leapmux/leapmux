import type { NotificationToastContent } from '~/components/common/Toast'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { showUserNotification } from './userNotification'

const showNotificationToast = vi.hoisted(() => vi.fn())
const dismissNotificationToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({ showNotificationToast, dismissNotificationToast }))

const showDesktopNotification = vi.hoisted(() => vi.fn())
vi.mock('~/lib/osNotification', () => ({ showDesktopNotification }))

const clearNotification = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({
  workerPrivate: { clearNotification },
}))

function setVisibility(state: DocumentVisibilityState) {
  Object.defineProperty(document, 'visibilityState', { value: state, configurable: true })
}

describe('showUserNotification', () => {
  beforeEach(() => {
    showNotificationToast.mockClear()
    dismissNotificationToast.mockClear()
    showDesktopNotification.mockClear()
    clearNotification.mockReset().mockResolvedValue({ cleared: true })
  })

  afterEach(() => {
    setVisibility('visible')
  })

  it('shows a toast and no desktop notification while the page is visible', () => {
    setVisibility('visible')
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Tests passed',
      body: 'All 42',
      sourceTabTitle: 'Builder',
    })

    expect(showNotificationToast).toHaveBeenCalledExactlyOnceWith({
      id: 'notice',
      title: 'Tests passed',
      body: 'All 42',
      sourceTabTitle: 'Builder',
      onDismiss: expect.any(Function),
    })
    expect(showDesktopNotification).not.toHaveBeenCalled()
  })

  it('clears the notification on the owning worker when the toast is dismissed', async () => {
    setVisibility('visible')
    const callerOnDismiss = vi.fn()
    showUserNotification({
      workerId: 'w1',
      id: 'notice-42',
      title: 'Tests passed',
      body: 'All 42',
      sourceTabTitle: 'Builder',
      onDismiss: callerOnDismiss,
    })

    const toastContent = showNotificationToast.mock.calls[0]?.[0] as NotificationToastContent | undefined
    expect(toastContent?.onDismiss).toBeTypeOf('function')
    toastContent?.onDismiss?.()
    await Promise.resolve()

    expect(callerOnDismiss).toHaveBeenCalledOnce()
    expect(clearNotification).toHaveBeenCalledExactlyOnceWith('w1', { id: 'notice-42' })
  })

  it('catches clearNotification errors without throwing unhandled rejections on toast dismiss', async () => {
    setVisibility('visible')
    clearNotification.mockRejectedValueOnce(new Error('channel closed'))
    showUserNotification({
      workerId: 'w1',
      id: 'notice-err',
      title: 'Tests passed',
      body: '',
      sourceTabTitle: undefined,
    })

    const toastContent = showNotificationToast.mock.calls[0]?.[0] as NotificationToastContent | undefined
    expect(() => toastContent?.onDismiss?.()).not.toThrow()
    await Promise.resolve()
    await Promise.resolve()

    expect(clearNotification).toHaveBeenCalledExactlyOnceWith('w1', { id: 'notice-err' })
  })

  it.each([
    ['empty workerId', '', 'notice'],
    ['empty notification id', 'w1', ''],
  ])('skips clearNotification on dismiss when %s is provided', (_label, workerId, id) => {
    setVisibility('visible')
    showUserNotification({
      workerId,
      id,
      title: 'Done',
      body: '',
      sourceTabTitle: undefined,
    })

    const toastContent = showNotificationToast.mock.calls[0]?.[0] as NotificationToastContent | undefined
    toastContent?.onDismiss?.()
    expect(clearNotification).not.toHaveBeenCalled()
  })

  // The toast stays for when the user comes back; the desktop notification is
  // what reaches them while they look elsewhere.
  it('shows a toast and a desktop notification while the page is hidden', () => {
    setVisibility('hidden')
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Build failed',
      body: 'error: 3 tests failed',
      sourceTabTitle: 'Builder',
    })

    expect(showNotificationToast).toHaveBeenCalledOnce()
    expect(showDesktopNotification).toHaveBeenCalledOnce()
    const [desktop] = showDesktopNotification.mock.calls[0]!
    expect(desktop.title).toBe('Build failed')
    expect(desktop.body).toBe('error: 3 tests failed\nFrom Builder')
  })

  it.each([
    [
      'no body and no source',
      '',
      undefined,
      '',
    ],
    // Without the filter, an empty body would open the text with a blank line.
    [
      'no body',
      '',
      'Builder',
      'From Builder',
    ],
    [
      'no source',
      'All 42',
      undefined,
      'All 42',
    ],
    [
      'an empty source title',
      'All 42',
      '',
      'All 42',
    ],
  ])('leaves the empty parts out of the desktop notification with %s', (_name, body, sourceTabTitle, desktopBody) => {
    setVisibility('hidden')
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Done',
      body,
      sourceTabTitle,
    })

    expect(showDesktopNotification.mock.calls[0]![0].body).toBe(desktopBody)
  })

  // The toast already showed the notification, so a desktop notification that
  // the platform refuses must not show a second toast.
  it('shows one toast when the desktop notification is unavailable', () => {
    setVisibility('hidden')
    showDesktopNotification.mockImplementationOnce((_opts: unknown, onUnavailable: () => void) => onUnavailable())
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Done',
      body: '',
      sourceTabTitle: undefined,
    })

    expect(showDesktopNotification).toHaveBeenCalledOnce()
    expect(showNotificationToast).toHaveBeenCalledOnce()
  })

  it('uses one tag for the same notification even while windows resolve its source differently', () => {
    setVisibility('hidden')
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Done',
      body: 'All 42',
      sourceTabTitle: 'Builder',
    })
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Done',
      body: 'All 42',
      sourceTabTitle: undefined,
    })

    const [first, second] = showDesktopNotification.mock.calls.map(call => call[0].tag)
    expect(first).toBe('leapmux-notify:notice')
    expect(second).toBe(first)
  })

  // The toast's button and a click on the desktop notification open the same
  // destination, and the click leaves no toast behind for a notification that
  // the user already acted on.
  it('opens the destination and dismisses the toast on a click on the desktop notification', () => {
    setVisibility('hidden')
    const run = vi.fn()
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Build ready',
      body: '',
      sourceTabTitle: undefined,
      destination: { label: 'Open Builder', run },
    })

    const [desktop] = showDesktopNotification.mock.calls[0]!
    expect(run).not.toHaveBeenCalled()
    desktop.open()
    expect(run).toHaveBeenCalledOnce()
    expect(dismissNotificationToast).toHaveBeenCalledExactlyOnceWith('notice')
  })

  it('gives a click nothing to open for a notification without a destination', () => {
    setVisibility('hidden')
    showUserNotification({
      workerId: 'w1',
      id: 'notice',
      title: 'Done',
      body: '',
      sourceTabTitle: undefined,
    })

    expect(showDesktopNotification.mock.calls[0]![0].open).toBeUndefined()
  })

  it('keeps distinct posts with the same text separate', () => {
    setVisibility('hidden')
    showUserNotification({
      workerId: 'w1',
      id: 'first',
      title: 'Done',
      body: '',
      sourceTabTitle: undefined,
    })
    showUserNotification({
      workerId: 'w1',
      id: 'second',
      title: 'Done',
      body: '',
      sourceTabTitle: undefined,
    })

    const [first, second] = showDesktopNotification.mock.calls.map(call => call[0].tag)
    expect(first).not.toBe(second)
  })
})
