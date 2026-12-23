import type { LocalBusyWork } from '~/api/platformBridge'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { createLogger } from '~/lib/logger'
import { motion } from '~/styles/tokens'

const log = createLogger('localStopConfirm')

export function isLocalBusyWorkEmpty(busy: LocalBusyWork): boolean {
  return busy.agents.length === 0 && busy.terminals.length === 0
}

export type LocalStopPromptIntent = 'switch-mode' | 'stop-worker'

/** Opens the busy-work confirmation dialog for `intent` and resolves with the user's choice. */
export type LocalStopPrompter = (intent: LocalStopPromptIntent, busy: LocalBusyWork) => Promise<boolean>

let prompter: LocalStopPrompter | null = null

function singleFlight<T>(run: () => Promise<T>): () => Promise<T> {
  let inFlight: Promise<T> | null = null
  return () => {
    if (inFlight)
      return inFlight
    const pending = run().finally(() => {
      inFlight = null
    })
    inFlight = pending
    return pending
  }
}

export function setLocalStopPrompter(fn: LocalStopPrompter | null): void {
  prompter = fn
}

async function runConfirmDesktopSwitchMode(): Promise<number | null> {
  const started = await platformBridge.beginSwitchMode()
  if (started.kind === 'blocked')
    return null
  if (started.kind === 'proceed')
    return started.switchId
  const currentPrompter = prompter
  if (!currentPrompter)
    return platformBridge.resolveSwitchModeConfirmation(started.promptId, true)
  let confirmed: boolean
  try {
    confirmed = await currentPrompter('switch-mode', started.busyWork)
  }
  catch (err) {
    log.warn('switch-mode confirmation prompt failed; proceeding fail-open', err)
    confirmed = true
  }
  return platformBridge.resolveSwitchModeConfirmation(started.promptId, confirmed)
}

export const confirmDesktopSwitchMode: () => Promise<number | null> = singleFlight(runConfirmDesktopSwitchMode)

/**
 * The active agents and terminal processes of Desktop Distributed's local Worker,
 * which `action` would stop. Null when there are none, when this app runs no local
 * Worker, and when the inspection fails, because a failure must not block the action.
 */
export async function inspectBusyWorkOfLocalWorker(action: 'stop-worker' | 'logout'): Promise<LocalBusyWork | null> {
  if (!getCapabilities().localWorker)
    return null
  try {
    const busy = await platformBridge.inspectLocalBusyWork()
    return isLocalBusyWorkEmpty(busy)
      ? null
      : busy
  }
  catch (err) {
    log.warn(`${action} busy-work inspection failed; proceeding fail-open`, err)
    return null
  }
}

async function runConfirmStopLocalWorker(): Promise<boolean> {
  const busy = await inspectBusyWorkOfLocalWorker('stop-worker')
  const currentPrompter = prompter
  if (busy === null || !currentPrompter)
    return true
  try {
    return await currentPrompter('stop-worker', busy)
  }
  catch (err) {
    log.warn('stop-worker confirmation prompt failed; proceeding fail-open', err)
    return true
  }
}

/**
 * Inspects Desktop Distributed's local Worker for active agents or terminal
 * processes and prompts before stopping it. Coalesces concurrent calls.
 */
export const requestStopLocalWorkerConfirm: () => Promise<boolean> = singleFlight(runConfirmStopLocalWorker)

async function runDesktopSwitchMode(): Promise<void> {
  const switchId = await confirmDesktopSwitchMode()
  if (switchId === null)
    return

  let handedToSwitchMode = false
  const overlay = document.createElement('div')
  const bg = getComputedStyle(document.documentElement).getPropertyValue('--background').trim() || '#000'
  overlay.style.cssText = `position:fixed;inset:0;z-index:2147483647;background:${bg};opacity:0;transition:opacity var(--transition)`
  document.body.appendChild(overlay)
  try {
    await new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        overlay.style.opacity = '1'
      })
      const fallback = setTimeout(resolve, motion.medium + 100)
      overlay.addEventListener('transitionend', () => {
        clearTimeout(fallback)
        resolve()
      }, { once: true })
    })

    handedToSwitchMode = true
    await platformBridge.switchMode(switchId)
  }
  catch (err) {
    if (!handedToSwitchMode)
      await platformBridge.cancelSwitchMode(switchId)
    log.warn('switch mode failed', err)
    return
  }
  finally {
    overlay.remove()
  }
  window.__leapmux_disconnectDesktop?.()
}

/**
 * Runs the desktop Switch Mode workflow behind one module-level single-flight
 * guard so multiple or remounted `UserMenuItems` instances cannot trigger
 * duplicate fade overlays or concurrent `switchMode()` calls.
 */
export const requestDesktopSwitchMode: () => Promise<void> = singleFlight(runDesktopSwitchMode)
