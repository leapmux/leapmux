import type { Component } from 'solid-js'
import type { LocalBusyWork, SwitchModeStartResult } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Dialog } from '~/components/common/Dialog'
import { TAURI_EVENT_APP_CONFIRM_QUIT } from '~/generated/contracts/desktop'
import {
  confirmDesktopSwitchMode,
  requestLogoutConfirm,
  requestStopLocalWorkerConfirm,
  setLocalStopPrompter,
} from '~/lib/localStopConfirm'
import { motion } from '~/styles/tokens'
import { deferred, flush, settle } from '~/test-support/async'
import { LocalStopConfirmHost } from './LocalStopConfirmHost'

const {
  ackQuitConfirmation,
  beginSwitchMode,
  inspectLocalBusyWork,
  localWorkerCap,
  onEvent,
  resolveQuitConfirmation,
  resolveSwitchModeConfirmation,
} = vi.hoisted(() => ({
  ackQuitConfirmation: vi.fn<(promptId: number) => Promise<boolean>>(),
  beginSwitchMode: vi.fn<() => Promise<SwitchModeStartResult>>(),
  inspectLocalBusyWork: vi.fn<() => Promise<LocalBusyWork>>(),
  localWorkerCap: { value: false },
  onEvent: vi.fn<(event: string, callback: (payload: unknown) => void) => Promise<() => void>>(),
  resolveQuitConfirmation: vi.fn<(promptId: number, confirm: boolean) => Promise<void>>(),
  resolveSwitchModeConfirmation: vi.fn<(promptId: number, confirm: boolean) => Promise<number | null>>(),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    getCapabilities: () => ({
      ...actual.getCapabilities(),
      localWorker: localWorkerCap.value,
    }),
    platformBridge: {
      ...actual.platformBridge,
      ackQuitConfirmation,
      beginSwitchMode,
      inspectLocalBusyWork,
      onEvent,
      resolveQuitConfirmation,
      resolveSwitchModeConfirmation,
    },
  }
})

const BUSY_WORK: LocalBusyWork = {
  agents: [
    {
      tabId: 'tab-agent',
      title: 'Fix auth bug',
      activeBackgroundTasks: ['Run unit tests'],
      activeChildAgents: ['Explore repo'],
    },
  ],
  terminals: [
    {
      tabId: 'tab-term',
      title: 'dev-shell',
      processes: [
        { pid: 42, name: 'sleep' },
      ],
      totalCount: 1,
    },
  ],
}

const SurfaceDialog: Component = () => (
  <Dialog title="Underlying modal" onClose={() => {}}>
    <button type="button" data-testid="underlying-action">Continue</button>
  </Dialog>
)

let eventHandler: ((payload: unknown) => void) | null = null
let unlistenMock: ReturnType<typeof vi.fn<() => void>>

function emitQuitEvent(payload: unknown) {
  expect(eventHandler).not.toBeNull()
  eventHandler?.(payload)
}

beforeEach(() => {
  eventHandler = null
  unlistenMock = vi.fn<() => void>()
  ackQuitConfirmation.mockReset()
  ackQuitConfirmation.mockResolvedValue(true)
  beginSwitchMode.mockReset()
  beginSwitchMode.mockResolvedValue({ kind: 'confirm', promptId: 100, busyWork: BUSY_WORK })
  resolveQuitConfirmation.mockReset()
  resolveQuitConfirmation.mockResolvedValue(undefined)
  resolveSwitchModeConfirmation.mockReset()
  resolveSwitchModeConfirmation.mockImplementation(async (_promptId, confirm) => confirm ? 200 : null)
  localWorkerCap.value = false
  inspectLocalBusyWork.mockReset()
  inspectLocalBusyWork.mockResolvedValue(BUSY_WORK)
  onEvent.mockReset()
  onEvent.mockImplementation(async (event, callback) => {
    if (event === TAURI_EVENT_APP_CONFIRM_QUIT)
      eventHandler = callback
    return unlistenMock
  })
})

afterEach(() => {
  vi.useRealTimers()
  cleanup()
  setLocalStopPrompter(null)
})

describe('LocalStopConfirmHost', () => {
  it('acknowledges a quit event and resolves true after two-click confirmation', async () => {
    render(() => <LocalStopConfirmHost />)
    await settle()

    emitQuitEvent({ promptId: 7, busyWork: BUSY_WORK })

    const dialog = await screen.findByTestId('local-stop-confirm-dialog')
    expect(ackQuitConfirmation).toHaveBeenCalledExactlyOnceWith(7)
    expect(within(dialog).getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()

    const confirmBtn = screen.getByTestId('local-stop-confirm-confirm')
    expect(confirmBtn).toHaveAccessibleName('Quit anyway')

    fireEvent.click(confirmBtn)
    expect(confirmBtn).toHaveAccessibleName('Confirm?')
    expect(resolveQuitConfirmation).not.toHaveBeenCalled()

    fireEvent.click(confirmBtn)
    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(7, true)
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()
  })

  it('ignores quit events that are declined or malformed', async () => {
    ackQuitConfirmation.mockResolvedValueOnce(false)
    render(() => <LocalStopConfirmHost />)
    await settle()

    emitQuitEvent({ promptId: 11, busyWork: BUSY_WORK })
    await settle()
    expect(ackQuitConfirmation).toHaveBeenCalledExactlyOnceWith(11)
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()

    ackQuitConfirmation.mockClear()
    emitQuitEvent(null)
    emitQuitEvent({ promptId: 0, busyWork: BUSY_WORK })
    emitQuitEvent({ promptId: -3, busyWork: BUSY_WORK })
    emitQuitEvent({ promptId: Number.NaN, busyWork: BUSY_WORK })
    emitQuitEvent({ promptId: 12 })
    emitQuitEvent({ promptId: 13, busyWork: null })
    emitQuitEvent({ promptId: 14, busyWork: {} })
    emitQuitEvent({
      promptId: 15,
      busyWork: { agents: [], terminals: [] },
    })
    await settle()

    expect(ackQuitConfirmation).not.toHaveBeenCalled()
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()
  })

  it('normalizes malformed entries in quit event payloads without crashing render', async () => {
    render(() => <LocalStopConfirmHost />)
    await settle()

    emitQuitEvent({
      promptId: 16,
      busyWork: {
        agents: [
          null,
          { tabId: 'a1', title: 'Partial agent' },
        ],
        terminals: [
          null,
          {
            tabId: 't1',
            title: 'Partial term',
            processes: [
              null,
              { pid: 99, name: 'node' },
            ],
          },
        ],
      },
    })

    const dialog = await screen.findByTestId('local-stop-confirm-dialog')
    expect(within(dialog).getByText('Partial agent')).toBeInTheDocument()
    expect(within(dialog).getByText('Partial term')).toBeInTheDocument()
    expect(within(dialog).getByText('node (pid 99)')).toBeInTheDocument()
  })

  it('resolves false and closes the dialog when a quit event is cancelled', async () => {
    render(() => <LocalStopConfirmHost />)
    await settle()

    emitQuitEvent({ promptId: 19, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')

    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(19, false)
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()
  })

  it('handles switch-mode confirmation and gives an active quit prompt precedence', async () => {
    render(() => <LocalStopConfirmHost />)
    await settle()

    const cancelled = confirmDesktopSwitchMode()
    const cancelDialog = await screen.findByTestId('local-stop-confirm-dialog')
    expect(within(cancelDialog).getByRole('heading', { name: 'Switch mode' })).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    await expect(cancelled).resolves.toBeNull()
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()

    const confirmed = confirmDesktopSwitchMode()
    await screen.findByTestId('local-stop-confirm-dialog')
    const confirmBtn = screen.getByTestId('local-stop-confirm-confirm')
    fireEvent.click(confirmBtn)
    fireEvent.click(confirmBtn)
    await expect(confirmed).resolves.toBe(200)
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()

    // While a quit prompt is open, switch-mode resolves null immediately and
    // leaves the quit prompt mounted.
    emitQuitEvent({ promptId: 23, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')
    expect(screen.getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()

    await expect(confirmDesktopSwitchMode()).resolves.toBeNull()
    expect(screen.getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()
  })

  it('supports stop-worker and logout prompts and resolves them false when superseded by a quit event', async () => {
    localWorkerCap.value = true
    render(() => <LocalStopConfirmHost />)
    await settle()

    // (1) stop-worker prompt superseded by quit event resolves false.
    const stopPromise = requestStopLocalWorkerConfirm()
    const stopDialog = await screen.findByTestId('local-stop-confirm-dialog')
    expect(within(stopDialog).getByRole('heading', { name: 'Stop local Worker' })).toBeInTheDocument()

    emitQuitEvent({ promptId: 81, busyWork: BUSY_WORK })
    await expect(stopPromise).resolves.toBe(false)
    expect(screen.getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(resolveQuitConfirmation).toHaveBeenCalledWith(81, false)

    // (2) logout prompt superseded by quit event resolves false.
    const logoutPromise = requestLogoutConfirm()
    const logoutDialog = await screen.findByTestId('local-stop-confirm-dialog')
    expect(within(logoutDialog).getByRole('heading', { name: 'Sign out' })).toBeInTheDocument()

    emitQuitEvent({ promptId: 82, busyWork: BUSY_WORK })
    await expect(logoutPromise).resolves.toBe(false)
    expect(screen.getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(resolveQuitConfirmation).toHaveBeenCalledWith(82, false)

    // (3) stop-worker prompt confirmed with two clicks resolves true.
    const confirmedStop = requestStopLocalWorkerConfirm()
    await screen.findByTestId('local-stop-confirm-dialog')
    const btn = screen.getByTestId('local-stop-confirm-confirm')
    fireEvent.click(btn)
    fireEvent.click(btn)
    await expect(confirmedStop).resolves.toBe(true)
  })

  it('supersedes an open or closing switch-mode prompt with a fresh unarmed quit dialog', async () => {
    vi.useFakeTimers()
    render(() => (
      <>
        <SurfaceDialog />
        <LocalStopConfirmHost />
      </>
    ))
    await flush()

    const underlying = screen.getByRole('dialog', { name: 'Underlying modal' })
    expect(underlying).not.toHaveAttribute('inert')

    // Case 1: switch-mode is open and armed ("Confirm?").
    const firstSwitch = confirmDesktopSwitchMode()
    await flush()
    const armedBtn = screen.getByTestId('local-stop-confirm-confirm')
    expect(armedBtn).toHaveAccessibleName('Switch mode anyway')
    fireEvent.click(armedBtn)
    expect(armedBtn).toHaveAccessibleName('Confirm?')
    expect(underlying).toHaveAttribute('inert')

    emitQuitEvent({ promptId: 31, busyWork: BUSY_WORK })
    await flush()

    await expect(firstSwitch).resolves.toBeNull()
    const firstQuitDialog = screen.getByTestId('local-stop-confirm-dialog')
    expect(within(firstQuitDialog).getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()
    expect(firstQuitDialog).not.toHaveAttribute('inert')
    expect(underlying).toHaveAttribute('inert')

    // Fresh unarmed button: first click only arms, does not resolve.
    const firstQuitBtn = screen.getByTestId('local-stop-confirm-confirm')
    expect(firstQuitBtn).toHaveAccessibleName('Quit anyway')
    fireEvent.click(firstQuitBtn)
    expect(firstQuitBtn).toHaveAccessibleName('Confirm?')
    expect(resolveQuitConfirmation).not.toHaveBeenCalled()

    // Dismiss first quit prompt so we can test superseding a closing switch-mode dialog.
    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(31, false)
    expect(underlying).not.toHaveAttribute('inert')

    // Case 2: switch-mode dialog is mid-close-fade after clicking [×].
    const secondSwitch = confirmDesktopSwitchMode()
    await flush()
    const switchDialog = screen.getByTestId('local-stop-confirm-dialog')
    expect(underlying).toHaveAttribute('inert')
    fireEvent.click(within(switchDialog).getByRole('button', { name: 'Close' }))
    expect(switchDialog).toHaveAttribute('data-closing', '')

    emitQuitEvent({ promptId: 32, busyWork: BUSY_WORK })
    await flush()

    await expect(secondSwitch).resolves.toBeNull()
    const secondQuitDialog = screen.getByTestId('local-stop-confirm-dialog')
    expect(within(secondQuitDialog).getByRole('heading', { name: 'Quit LeapMux' })).toBeInTheDocument()
    expect(secondQuitDialog).not.toHaveAttribute('data-closing')
    expect(secondQuitDialog).not.toHaveAttribute('inert')
    expect(underlying).toHaveAttribute('inert')

    // Advancing past Dialog's close fade must not cancel the new quit dialog.
    vi.advanceTimersByTime(motion.fast + 50)
    await flush()
    expect(screen.getByTestId('local-stop-confirm-dialog')).toBeInTheDocument()
    expect(resolveQuitConfirmation).toHaveBeenCalledTimes(1)
  })

  it('covers underlying open dialogs with inert and restores focus on dismiss', async () => {
    render(() => (
      <>
        <SurfaceDialog />
        <LocalStopConfirmHost />
      </>
    ))
    await settle()

    const underlying = screen.getByRole('dialog', { name: 'Underlying modal' })
    const trigger = screen.getByTestId('underlying-action')
    trigger.focus()
    expect(document.activeElement).toBe(trigger)
    expect(underlying).not.toHaveAttribute('inert')

    emitQuitEvent({ promptId: 41, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')
    expect(underlying).toHaveAttribute('inert')

    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(underlying).not.toHaveAttribute('inert')
    expect(document.activeElement).toBe(trigger)
  })

  it('preserves inert on underlying dialogs that another modal host already covered', async () => {
    render(() => (
      <>
        <SurfaceDialog />
        <LocalStopConfirmHost />
      </>
    ))
    await settle()

    const underlying = screen.getByRole('dialog', { name: 'Underlying modal' })
    underlying.setAttribute('inert', '')

    emitQuitEvent({ promptId: 42, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')
    expect(underlying).toHaveAttribute('inert')

    fireEvent.click(screen.getByTestId('local-stop-confirm-cancel'))
    expect(underlying).toHaveAttribute('inert')
  })

  it('cancels an active quit prompt and releases covered dialogs on unmount and pagehide', async () => {
    // (a1) Unmount while quit prompt is open.
    const first = render(() => (
      <>
        <SurfaceDialog />
        <LocalStopConfirmHost />
      </>
    ))
    await settle()
    const underlying1 = screen.getByRole('dialog', { name: 'Underlying modal' })
    emitQuitEvent({ promptId: 51, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')
    expect(underlying1).toHaveAttribute('inert')

    first.unmount()
    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(51, false)
    expect(underlying1).not.toHaveAttribute('inert')
    expect(unlistenMock).toHaveBeenCalledOnce()

    // (a2) pagehide while quit prompt is open.
    resolveQuitConfirmation.mockClear()
    unlistenMock.mockClear()
    const second = render(() => (
      <>
        <SurfaceDialog />
        <LocalStopConfirmHost />
      </>
    ))
    await settle()
    const underlying2 = screen.getByRole('dialog', { name: 'Underlying modal' })
    emitQuitEvent({ promptId: 52, busyWork: BUSY_WORK })
    await screen.findByTestId('local-stop-confirm-dialog')
    expect(underlying2).toHaveAttribute('inert')

    window.dispatchEvent(new Event('pagehide'))
    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(52, false)
    expect(underlying2).not.toHaveAttribute('inert')
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()

    // Subsequent unmount is idempotent and does not double-resolve.
    second.unmount()
    expect(resolveQuitConfirmation).toHaveBeenCalledTimes(1)
  })

  it('releases a claimed prompt when unmounted mid-ack without mounting a dialog', async () => {
    const ackDeferred = deferred<boolean>()
    ackQuitConfirmation.mockReturnValueOnce(ackDeferred.promise)

    const { unmount } = render(() => <LocalStopConfirmHost />)
    await settle()

    emitQuitEvent({ promptId: 61, busyWork: BUSY_WORK })
    expect(ackQuitConfirmation).toHaveBeenCalledExactlyOnceWith(61)

    unmount()
    ackDeferred.resolve(true)
    await settle()

    expect(resolveQuitConfirmation).toHaveBeenCalledExactlyOnceWith(61, false)
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()
  })

  it('ignores post-disposal quit events and cleans up the pagehide listener', async () => {
    const removeSpy = vi.spyOn(window, 'removeEventListener')
    const deferredListen = deferred<() => void>()
    let capturedCallback: ((payload: unknown) => void) | null = null
    onEvent.mockImplementationOnce(async (_event, cb) => {
      capturedCallback = cb
      return deferredListen.promise
    })

    const { unmount } = render(() => <LocalStopConfirmHost />)
    unmount()

    expect(removeSpy).toHaveBeenCalledWith('pagehide', expect.any(Function))
    const lateUnlisten = vi.fn<() => void>()
    deferredListen.resolve(lateUnlisten)
    await settle()
    expect(lateUnlisten).toHaveBeenCalledOnce()

    // Simulate a late event firing after disposal: must neither ack nor resolve.
    expect(capturedCallback).not.toBeNull()
    capturedCallback!({ promptId: 71, busyWork: BUSY_WORK })
    await settle()
    expect(ackQuitConfirmation).not.toHaveBeenCalled()
    expect(resolveQuitConfirmation).not.toHaveBeenCalled()
    expect(screen.queryByTestId('local-stop-confirm-dialog')).toBeNull()

    // Also verify pagehide disposal ignores subsequent quit events.
    const host2 = render(() => <LocalStopConfirmHost />)
    await settle()
    const handlerBeforePagehide = eventHandler
    window.dispatchEvent(new Event('pagehide'))
    handlerBeforePagehide?.({ promptId: 72, busyWork: BUSY_WORK })
    await settle()
    expect(ackQuitConfirmation).not.toHaveBeenCalled()
    expect(resolveQuitConfirmation).not.toHaveBeenCalled()
    host2.unmount()
    removeSpy.mockRestore()
  })
})
