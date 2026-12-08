import type { ActionPerformed } from '@tauri-apps/plugin-notification'
import type { LoggerCapture } from '~/test-support/loggerCapture'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { createNotificationClickRouter, REMEMBERED_NOTIFICATION_CLICKS } from './desktopNotificationClicks'

let logs: LoggerCapture

beforeEach(() => {
  logs = captureLoggerOutput()
})

afterEach(() => {
  logs.restore()
})

/** An `actionPerformed` payload in the form that the plugin sends on desktop. */
function performed(actionId: string, id: number | undefined): ActionPerformed {
  return {
    actionId,
    inputValue: null,
    notification: id === undefined
      ? null
      : {
          id,
          title: 'Build ready',
          groupSummary: false,
          data: {},
          extra: {},
          attachments: [],
        },
  }
}

/** A router over a fake plugin: `click` delivers an action to the listener that the router registered. */
function setup(ids: number[] = [1, 2, 3, 4, 5]) {
  let listener: ((event: ActionPerformed) => void) | undefined
  const listen = vi.fn(async (handler: (event: ActionPerformed) => void) => {
    listener = handler
  })
  const nextId = vi.fn(() => {
    const id = ids.shift()
    if (id === undefined)
      throw new Error('The test ran out of notification ids.')
    return id
  })
  const router = createNotificationClickRouter({ listen, nextId })
  return {
    router,
    listen,
    nextId,
    click: (event: ActionPerformed) => {
      if (!listener)
        throw new Error('The router registered no listener.')
      listener(event)
    },
  }
}

describe('createNotificationClickRouter', () => {
  it('runs what a click on a notification opens, once', async () => {
    const { router, click } = setup()
    const open = vi.fn()
    const id = await router.register(open)
    expect(id).toBe(1)

    click(performed('tap', 1))
    click(performed('tap', 1))
    expect(open).toHaveBeenCalledOnce()
  })

  it('keeps each notification to its own click', async () => {
    const { router, click } = setup()
    const first = vi.fn()
    const second = vi.fn()
    await router.register(first)
    await router.register(second)

    click(performed('tap', 2))
    expect(second).toHaveBeenCalledOnce()
    expect(first).not.toHaveBeenCalled()
  })

  // Every window of the app receives every click, and only the window that
  // showed the notification knows what it opens.
  it('ignores an action button, a notification that this page did not show, and a click with no notification', async () => {
    const { router, click } = setup()
    const open = vi.fn()
    await router.register(open)

    click(performed('reply', 1))
    click(performed('tap', 99))
    click(performed('tap', undefined))
    expect(open).not.toHaveBeenCalled()

    click(performed('tap', 1))
    expect(open).toHaveBeenCalledOnce()
  })

  // The plugin reports no click on a notification that it showed while
  // nothing listened, so the id comes only after the listener exists.
  it('listens once, before it hands out the first id', async () => {
    const listening = deferred<void>()
    const listen = vi.fn(() => listening.promise)
    let drawn = 0
    const nextId = vi.fn(() => ++drawn)
    const router = createNotificationClickRouter({ listen, nextId })

    const first = router.register(vi.fn())
    const second = router.register(vi.fn())
    await Promise.resolve()
    expect(nextId).not.toHaveBeenCalled()

    listening.resolve()
    expect(await first).toBe(1)
    expect(await second).toBe(2)
    expect(listen).toHaveBeenCalledOnce()
  })

  it('draws another id when the one drawn is taken', async () => {
    const { router } = setup([4, 4, 9])
    expect(await router.register(vi.fn())).toBe(4)
    expect(await router.register(vi.fn())).toBe(9)
  })

  it('forgets the oldest notification past its capacity', async () => {
    const count = REMEMBERED_NOTIFICATION_CLICKS + 1
    const { router, click } = setup(Array.from({ length: count }, (_, index) => index + 1))
    const oldest = vi.fn()
    await router.register(oldest)
    const opens = []
    for (let index = 1; index < count; index++) {
      const open = vi.fn()
      opens.push(open)
      await router.register(open)
    }

    click(performed('tap', 1))
    expect(oldest).not.toHaveBeenCalled()
    click(performed('tap', 2))
    expect(opens[0]).toHaveBeenCalledOnce()
  })

  // The notification still shows, and a click still brings the window
  // forward: only the tab stays closed.
  it('hands out no id while it cannot listen, and tries again for the next notification', async () => {
    const listen = vi.fn()
      .mockRejectedValueOnce(new Error('the plugin refused the listener'))
      .mockResolvedValueOnce(undefined)
    const router = createNotificationClickRouter({
      listen,
      nextId: () => 3,
    })

    await expect(router.register(vi.fn())).resolves.toBeUndefined()
    expect(logs.messages('warn', 'desktop-notification-clicks')).toEqual(['cannot listen for clicks on desktop notifications'])
    await expect(router.register(vi.fn())).resolves.toBe(3)
    expect(listen).toHaveBeenCalledTimes(2)
  })

  // Two notifications can wait on the same listen. A failed listen fails both,
  // and the next notification after them listens again.
  it('hands out no id to every notification that waited on a failed listen', async () => {
    const listening = deferred<void>()
    const listen = vi.fn()
      .mockReturnValueOnce(listening.promise)
      .mockResolvedValueOnce(undefined)
    const nextId = vi.fn(() => 6)
    const router = createNotificationClickRouter({ listen, nextId })

    const first = router.register(vi.fn())
    const second = router.register(vi.fn())
    listening.reject(new Error('the plugin refused the listener'))

    await expect(first).resolves.toBeUndefined()
    await expect(second).resolves.toBeUndefined()
    expect(nextId).not.toHaveBeenCalled()
    await expect(router.register(vi.fn())).resolves.toBe(6)
    expect(listen).toHaveBeenCalledTimes(2)
  })

  it('does not clobber a newer listener promise when a stale rejection settles later', async () => {
    const failedListen = deferred<void>()
    const listen = vi.fn()
      .mockReturnValueOnce(failedListen.promise)
      .mockResolvedValueOnce(undefined)
    let next = 0
    const router = createNotificationClickRouter({
      listen,
      nextId: () => ++next,
    })

    const first = router.register(vi.fn())
    failedListen.reject(new Error('transient plugin error'))

    // Schedule a third registration right after `first` clears `listening`,
    // then attach `second` to the still-stored rejected promise so `second`'s
    // catch runs after `third` has already installed the healthy listener.
    let third: Promise<number | undefined> | undefined
    const scheduled = Promise.resolve().then(() => {
      third = router.register(vi.fn())
    })
    const second = router.register(vi.fn())

    await expect(first).resolves.toBeUndefined()
    await expect(second).resolves.toBeUndefined()
    await scheduled
    await expect(third).resolves.toBe(1)

    // A subsequent registration must reuse the healthy listener installed by `third`.
    await expect(router.register(vi.fn())).resolves.toBe(2)
    expect(listen).toHaveBeenCalledTimes(2)
  })

  // 0 is a valid numeric id (not an absent one), so the router must not treat
  // it as falsy.
  it('opens a notification that was shown under the id 0', async () => {
    const { router, click } = setup([0])
    const open = vi.fn()
    expect(await router.register(open)).toBe(0)

    click(performed('tap', 0))
    expect(open).toHaveBeenCalledOnce()
  })

  // Only the ids that wait for a click count against the capacity: a click
  // frees its id, so a later notification can be shown under it again.
  it('hands out the id of a clicked notification again', async () => {
    const { router, click } = setup([1, 1])
    const first = vi.fn()
    const second = vi.fn()
    expect(await router.register(first)).toBe(1)
    click(performed('tap', 1))

    expect(await router.register(second)).toBe(1)
    click(performed('tap', 1))
    expect(first).toHaveBeenCalledOnce()
    expect(second).toHaveBeenCalledOnce()
  })
})
