import type { Browser } from '@playwright/test'
import { execFile } from 'node:child_process'
import { constants, setPriority } from 'node:os'
import process from 'node:process'
import { promisify } from 'node:util'

const execFileAsync = promisify(execFile)

export interface PriorityDeps {
  platform?: NodeJS.Platform
  setOsPriority?: (pid: number, priority: number) => void
  runTaskpolicy?: (pid: number) => Promise<void>
}

interface ProcessInfoEntry {
  id?: number
}

interface SystemInfoProcessResponse {
  processInfo?: ProcessInfoEntry[]
}

const HIGH_PRIORITIES: readonly number[] = [
  constants.priority.PRIORITY_HIGH,
  constants.priority.PRIORITY_ABOVE_NORMAL,
]

async function defaultRunTaskpolicy(pid: number): Promise<void> {
  // Remove background throttling (-B) and pin to highest non-sudo throughput
  // and latency QoS tier (-t 0 -l 0) so macOS schedules capture on P-cores.
  await execFileAsync('taskpolicy', [
    '-B',
    '-t',
    '0',
    '-l',
    '0',
    '-p',
    String(pid),
  ])
}

/**
 * Raise OS scheduling priority for capture processes as high as unprivileged
 * permissions allow on the current platform. Best-effort: never throws.
 *
 * - macOS: promotes out of background throttling into QoS tier 0 via
 *   `taskpolicy`, then attempts `setPriority` if privileged.
 * - Windows: raises to `PRIORITY_HIGH` or `PRIORITY_ABOVE_NORMAL` without UAC.
 * - Linux/Unix: attempts `setPriority` (succeeds under `CAP_SYS_NICE` or
 *   permissive `RLIMIT_NICE`, silently ignored otherwise).
 */
export async function boostCaptureProcessPriority(
  pids: readonly number[],
  deps: PriorityDeps = {},
): Promise<number[]> {
  const platform = deps.platform ?? process.platform
  const setOsPriority = deps.setOsPriority ?? setPriority
  const runTaskpolicy = deps.runTaskpolicy ?? defaultRunTaskpolicy
  const uniquePids = [
    ...new Set(pids.filter(pid => Number.isInteger(pid) && pid > 0)),
  ]
  const boosted: number[] = []

  for (const pid of uniquePids) {
    let raised = false
    if (platform === 'darwin') {
      try {
        await runTaskpolicy(pid)
        raised = true
      }
      catch {
        // Best-effort: process may have exited or taskpolicy may be unavailable.
      }
    }
    for (const priority of HIGH_PRIORITIES) {
      try {
        setOsPriority(pid, priority)
        raised = true
        break
      }
      catch {
        // Unprivileged Unix refuses negative nice values; try next fallback.
      }
    }
    if (raised)
      boosted.push(pid)
  }

  return boosted
}

/** Collect Chromium browser, renderer, GPU, and utility PIDs via CDP SystemInfo. */
export async function collectBrowserPids(browser: Browser): Promise<number[]> {
  let cdp: Awaited<ReturnType<Browser['newBrowserCDPSession']>> | undefined
  try {
    cdp = await browser.newBrowserCDPSession()
    const info = await cdp.send('SystemInfo.getProcessInfo') as SystemInfoProcessResponse
    const pids = (info.processInfo ?? [])
      .map(entry => entry.id)
      .filter((id): id is number => typeof id === 'number' && Number.isInteger(id) && id > 0)
    return [
      ...new Set(pids),
    ]
  }
  catch {
    return []
  }
  finally {
    await cdp?.detach().catch(() => {})
  }
}

/** Boost scheduling priority of the current capture process and a Playwright Chromium browser. */
export async function boostVideoBrowserPriority(
  browser: Browser,
  deps: PriorityDeps = {},
): Promise<number[]> {
  const browserPids = await collectBrowserPids(browser)
  return boostCaptureProcessPriority([process.pid, ...browserPids], deps)
}
