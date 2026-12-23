import type { LocalStopPromptIntent } from './localStopConfirm'
import type { LocalBusyWork, SwitchModeStartResult } from '~/api/platformBridge'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { platformBridge } from '~/api/platformBridge'
import {
  confirmDesktopSwitchMode,
  inspectBusyWorkOfLocalWorker,
  isLocalBusyWorkEmpty,
  requestDesktopSwitchMode,
  requestStopLocalWorkerConfirm,
  setLocalStopPrompter,
} from './localStopConfirm'

const mockLocalWorkerCap = vi.hoisted(() => ({ value: false }))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    getCapabilities: () => ({
      ...actual.getCapabilities(),
      localWorker: mockLocalWorkerCap.value,
    }),
  }
})

const emptyWork: LocalBusyWork = { agents: [], terminals: [] }
const busyWork: LocalBusyWork = {
  agents: [
    {
      tabId: 'agent-1',
      title: 'Refactor auth',
      activeBackgroundTasks: ['Run unit tests'],
      activeChildAgents: [],
    },
  ],
  terminals: [],
}

beforeEach(() => {
  mockLocalWorkerCap.value = false
})

afterEach(() => {
  setLocalStopPrompter(null)
  vi.restoreAllMocks()
})

describe('isLocalBusyWorkEmpty', () => {
  it('reports empty only when both agents and terminals are empty', () => {
    expect(isLocalBusyWorkEmpty(emptyWork)).toBe(true)
    expect(isLocalBusyWorkEmpty(busyWork)).toBe(false)
    expect(isLocalBusyWorkEmpty({
      agents: [],
      terminals: [
        {
          tabId: 'term-1',
          title: 'Dev server',
          processes: [
            { pid: 123, name: 'vite' },
          ],
          totalCount: 1,
        },
      ],
    })).toBe(false)
  })
})

describe('confirmDesktopSwitchMode', () => {
  it('returns the switchId without calling the prompter when Rust authorizes immediately', async () => {
    vi.spyOn(platformBridge, 'beginSwitchMode').mockResolvedValue({ kind: 'proceed', switchId: 4 })
    const prompter = vi.fn(async () => false)
    setLocalStopPrompter(prompter)

    await expect(confirmDesktopSwitchMode()).resolves.toBe(4)
    expect(prompter).not.toHaveBeenCalled()
  })

  it('returns null without calling the prompter when Rust blocks switch mode', async () => {
    vi.spyOn(platformBridge, 'beginSwitchMode').mockResolvedValue({ kind: 'blocked' })
    const prompter = vi.fn(async () => true)
    setLocalStopPrompter(prompter)

    await expect(confirmDesktopSwitchMode()).resolves.toBeNull()
    expect(prompter).not.toHaveBeenCalled()
  })

  it('forwards the registered prompter answer to resolveSwitchModeConfirmation', async () => {
    vi.spyOn(platformBridge, 'beginSwitchMode')
      .mockResolvedValueOnce({ kind: 'confirm', promptId: 10, busyWork })
      .mockResolvedValueOnce({ kind: 'confirm', promptId: 11, busyWork })
    const resolveSpy = vi.spyOn(platformBridge, 'resolveSwitchModeConfirmation')
      .mockResolvedValueOnce(null)
      .mockResolvedValueOnce(21)
    const prompter = vi.fn<(_intent: LocalStopPromptIntent, _busy: LocalBusyWork) => Promise<boolean>>()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    setLocalStopPrompter(prompter)

    await expect(confirmDesktopSwitchMode()).resolves.toBeNull()
    await expect(confirmDesktopSwitchMode()).resolves.toBe(21)
    expect(prompter).toHaveBeenCalledTimes(2)
    expect(prompter).toHaveBeenCalledWith('switch-mode', busyWork)
    expect(resolveSpy).toHaveBeenNthCalledWith(1, 10, false)
    expect(resolveSpy).toHaveBeenNthCalledWith(2, 11, true)
  })

  it('fails open to Rust resolution when no prompter is registered or when the prompter throws or rejects', async () => {
    vi.spyOn(platformBridge, 'beginSwitchMode').mockResolvedValue({ kind: 'confirm', promptId: 3, busyWork })
    const resolveSpy = vi.spyOn(platformBridge, 'resolveSwitchModeConfirmation')
      .mockImplementation(async (_id, confirm) => confirm ? 9 : null)

    // No prompter registered.
    await expect(confirmDesktopSwitchMode()).resolves.toBe(9)

    // Rejecting prompter fails open and clears inFlight.
    setLocalStopPrompter(async () => {
      throw new Error('prompt failed asynchronously')
    })
    await expect(confirmDesktopSwitchMode()).resolves.toBe(9)

    // Synchronously throwing prompter fails open and clears inFlight.
    setLocalStopPrompter(() => {
      throw new Error('prompt failed synchronously')
    })
    await expect(confirmDesktopSwitchMode()).resolves.toBe(9)

    // Healthy prompter works on the next call.
    const healthy = vi.fn(async () => false)
    setLocalStopPrompter(healthy)
    await expect(confirmDesktopSwitchMode()).resolves.toBeNull()
    expect(healthy).toHaveBeenCalledOnce()
    expect(resolveSpy).toHaveBeenLastCalledWith(3, false)
  })

  it('coalesces concurrent calls and starts fresh after settlement', async () => {
    let resolveStart!: (value: SwitchModeStartResult) => void
    const startSpy = vi.spyOn(platformBridge, 'beginSwitchMode')
      .mockImplementationOnce(() => new Promise<SwitchModeStartResult>((resolve) => {
        resolveStart = resolve
      }))
      .mockResolvedValueOnce({ kind: 'confirm', promptId: 2, busyWork })
    vi.spyOn(platformBridge, 'resolveSwitchModeConfirmation')
      .mockImplementation(async (_id, confirm) => confirm ? 7 : null)

    let resolvePrompt!: (confirmed: boolean) => void
    const prompter = vi.fn<(_intent: LocalStopPromptIntent, _busy: LocalBusyWork) => Promise<boolean>>()
      .mockImplementationOnce(() => new Promise<boolean>((resolve) => {
        resolvePrompt = resolve
      }))
      .mockResolvedValueOnce(true)
    setLocalStopPrompter(prompter)

    const first = confirmDesktopSwitchMode()
    const second = confirmDesktopSwitchMode()
    expect(first).toBe(second)
    expect(startSpy).toHaveBeenCalledOnce()

    resolveStart({ kind: 'confirm', promptId: 1, busyWork })
    await vi.waitFor(() => expect(prompter).toHaveBeenCalledOnce())
    resolvePrompt(false)

    await expect(first).resolves.toBeNull()
    await expect(second).resolves.toBeNull()

    await expect(confirmDesktopSwitchMode()).resolves.toBe(7)
    expect(startSpy).toHaveBeenCalledTimes(2)
    expect(prompter).toHaveBeenCalledTimes(2)
  })
})

describe('inspectBusyWorkOfLocalWorker', () => {
  it('answers null without inspecting when this app runs no local Worker', async () => {
    const inspectSpy = vi.spyOn(platformBridge, 'inspectLocalBusyWork')
    await expect(inspectBusyWorkOfLocalWorker('logout')).resolves.toBeNull()
    expect(inspectSpy).not.toHaveBeenCalled()
  })

  it('answers the busy work, and null for an idle Worker and for a failed inspection', async () => {
    mockLocalWorkerCap.value = true
    vi.spyOn(platformBridge, 'inspectLocalBusyWork')
      .mockResolvedValueOnce(busyWork)
      .mockResolvedValueOnce(emptyWork)
      .mockRejectedValueOnce(new Error('ipc timeout'))

    await expect(inspectBusyWorkOfLocalWorker('logout')).resolves.toEqual(busyWork)
    await expect(inspectBusyWorkOfLocalWorker('logout')).resolves.toBeNull()
    await expect(inspectBusyWorkOfLocalWorker('logout')).resolves.toBeNull()
  })
})

describe('requestStopLocalWorkerConfirm', () => {
  it('prompts only when the local Worker is busy, and answers what the user chose', async () => {
    mockLocalWorkerCap.value = true
    vi.spyOn(platformBridge, 'inspectLocalBusyWork')
      .mockResolvedValueOnce(emptyWork)
      .mockResolvedValueOnce(busyWork)
      .mockResolvedValueOnce(busyWork)
    const prompter = vi.fn<(_intent: LocalStopPromptIntent, _busy: LocalBusyWork) => Promise<boolean>>()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    setLocalStopPrompter(prompter)

    await expect(requestStopLocalWorkerConfirm()).resolves.toBe(true)
    expect(prompter).not.toHaveBeenCalled()

    await expect(requestStopLocalWorkerConfirm()).resolves.toBe(false)
    expect(prompter).toHaveBeenLastCalledWith('stop-worker', busyWork)
    await expect(requestStopLocalWorkerConfirm()).resolves.toBe(true)
  })

  it('goes on when no prompter is registered or the prompter fails', async () => {
    mockLocalWorkerCap.value = true
    vi.spyOn(platformBridge, 'inspectLocalBusyWork').mockResolvedValue(busyWork)
    await expect(requestStopLocalWorkerConfirm()).resolves.toBe(true)
    setLocalStopPrompter(async () => {
      throw new Error('prompt failed')
    })
    await expect(requestStopLocalWorkerConfirm()).resolves.toBe(true)
  })

  it('coalesces concurrent calls', async () => {
    mockLocalWorkerCap.value = true
    let resolveInspect!: (busy: LocalBusyWork) => void
    const inspectSpy = vi.spyOn(platformBridge, 'inspectLocalBusyWork')
      .mockImplementationOnce(() => new Promise<LocalBusyWork>((resolve) => {
        resolveInspect = resolve
      }))

    const first = requestStopLocalWorkerConfirm()
    expect(requestStopLocalWorkerConfirm()).toBe(first)
    expect(inspectSpy).toHaveBeenCalledOnce()

    resolveInspect(emptyWork)
    await expect(first).resolves.toBe(true)
  })
})

describe('requestDesktopSwitchMode', () => {
  it('coalesces concurrent switch-mode transitions into one fade and switchMode(switchId) call', async () => {
    let resolvePrompt!: (confirmed: boolean) => void
    vi.spyOn(platformBridge, 'beginSwitchMode').mockResolvedValue({ kind: 'confirm', promptId: 5, busyWork })
    vi.spyOn(platformBridge, 'resolveSwitchModeConfirmation').mockResolvedValue(42)
    setLocalStopPrompter(() => new Promise<boolean>((resolve) => {
      resolvePrompt = resolve
    }))
    const switchSpy = vi.spyOn(platformBridge, 'switchMode').mockResolvedValue(undefined)
    const disconnectSpy = vi.fn()
    const previousDisconnect = window.__leapmux_disconnectDesktop
    window.__leapmux_disconnectDesktop = disconnectSpy
    try {
      const first = requestDesktopSwitchMode()
      const second = requestDesktopSwitchMode()
      expect(first).toBe(second)

      await vi.waitFor(() => expect(resolvePrompt).toBeDefined())
      resolvePrompt(true)
      await first

      expect(switchSpy).toHaveBeenCalledExactlyOnceWith(42)
      expect(disconnectSpy).toHaveBeenCalledOnce()
      expect(document.querySelector('[style*="2147483647"]')).toBeNull()
    }
    finally {
      if (previousDisconnect === undefined)
        delete window.__leapmux_disconnectDesktop
      else
        window.__leapmux_disconnectDesktop = previousDisconnect
    }
  })

  it('catches switchMode failure, removes the overlay, and skips disconnect', async () => {
    vi.spyOn(platformBridge, 'beginSwitchMode').mockResolvedValue({ kind: 'proceed', switchId: 8 })
    vi.spyOn(platformBridge, 'switchMode').mockRejectedValueOnce(new Error('rpc failed'))
    const disconnectSpy = vi.fn()
    const previousDisconnect = window.__leapmux_disconnectDesktop
    window.__leapmux_disconnectDesktop = disconnectSpy
    try {
      await expect(requestDesktopSwitchMode()).resolves.toBeUndefined()
      expect(disconnectSpy).not.toHaveBeenCalled()
      expect(document.querySelector('[style*="2147483647"]')).toBeNull()
    }
    finally {
      if (previousDisconnect === undefined)
        delete window.__leapmux_disconnectDesktop
      else
        window.__leapmux_disconnectDesktop = previousDisconnect
    }
  })

  it('skips fade and switchMode when beginSwitchMode is blocked or confirmation resolution is superseded', async () => {
    const switchSpy = vi.spyOn(platformBridge, 'switchMode').mockResolvedValue(undefined)
    const beginSpy = vi.spyOn(platformBridge, 'beginSwitchMode')
      .mockResolvedValueOnce({ kind: 'blocked' })
      .mockResolvedValueOnce({ kind: 'confirm', promptId: 9, busyWork })
    const resolveSpy = vi.spyOn(platformBridge, 'resolveSwitchModeConfirmation')
      .mockResolvedValueOnce(null)
    setLocalStopPrompter(async () => true)

    await requestDesktopSwitchMode()
    await requestDesktopSwitchMode()

    expect(beginSpy).toHaveBeenCalledTimes(2)
    expect(resolveSpy).toHaveBeenCalledExactlyOnceWith(9, true)
    expect(switchSpy).not.toHaveBeenCalled()
    expect(document.querySelector('[style*="2147483647"]')).toBeNull()
  })
})
