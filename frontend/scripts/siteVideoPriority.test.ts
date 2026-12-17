import type { Browser } from '@playwright/test'
import { constants } from 'node:os'
import process from 'node:process'
import { describe, expect, it, vi } from 'vitest'
import { boostCaptureProcessPriority, boostVideoBrowserPriority, collectBrowserPids } from './siteVideoPriority'

describe('boostCaptureProcessPriority', () => {
  it('applies macOS taskpolicy QoS tier 0 and ignores EACCES from setPriority without throwing', async () => {
    const taskpolicyPids: number[] = []
    const boosted = await boostCaptureProcessPriority([101, 101, -1, 0, 202], {
      platform: 'darwin',
      runTaskpolicy: async (pid) => {
        taskpolicyPids.push(pid)
      },
      setOsPriority: () => {
        throw new Error('EACCES')
      },
    })
    expect(taskpolicyPids).toEqual([101, 202])
    expect(boosted).toEqual([101, 202])
  })

  it('falls back from PRIORITY_HIGH to PRIORITY_ABOVE_NORMAL on Windows/Linux when high is refused', async () => {
    const attempted: Array<[number, number]> = []
    const boosted = await boostCaptureProcessPriority([555], {
      platform: 'win32',
      setOsPriority: (pid, priority) => {
        attempted.push([pid, priority])
        if (priority === constants.priority.PRIORITY_HIGH)
          throw new Error('EPERM')
      },
    })
    expect(attempted).toEqual([
      [555, constants.priority.PRIORITY_HIGH],
      [555, constants.priority.PRIORITY_ABOVE_NORMAL],
    ])
    expect(boosted).toEqual([555])
  })

  it('returns empty array without throwing when unprivileged Linux refuses all priority increases', async () => {
    const boosted = await boostCaptureProcessPriority([999], {
      platform: 'linux',
      setOsPriority: () => {
        throw new Error('EACCES')
      },
    })
    expect(boosted).toEqual([])
  })

  it('ignores non-positive or non-integer PIDs and still counts macOS PID when setPriority succeeds after taskpolicy fails', async () => {
    const setOsPriority = vi.fn()
    const runTaskpolicy = vi.fn(async () => {
      throw new Error('ENOENT')
    })

    expect(await boostCaptureProcessPriority([0, -5, 1.5, Number.NaN], {
      platform: 'darwin',
      runTaskpolicy,
      setOsPriority,
    })).toEqual([])
    expect(runTaskpolicy).not.toHaveBeenCalled()
    expect(setOsPriority).not.toHaveBeenCalled()

    const boosted = await boostCaptureProcessPriority([777], {
      platform: 'darwin',
      runTaskpolicy,
      setOsPriority,
    })
    expect(boosted).toEqual([777])
    expect(setOsPriority).toHaveBeenCalledWith(777, constants.priority.PRIORITY_HIGH)
  })
})

describe('collectBrowserPids and boostVideoBrowserPriority', () => {
  it('collects unique positive Chromium process IDs via CDP SystemInfo and detaches the session', async () => {
    const detach = vi.fn(async () => {})
    const browser = {
      newBrowserCDPSession: async () => ({
        send: async (method: string) => {
          expect(method).toBe('SystemInfo.getProcessInfo')
          return {
            processInfo: [
              { type: 'browser', id: 1000 },
              { type: 'renderer', id: 1001 },
              { type: 'renderer', id: 1001 },
              { type: 'gpu', id: 0 },
            ],
          }
        },
        detach,
      }),
    } as unknown as Browser

    expect(await collectBrowserPids(browser)).toEqual([1000, 1001])
    expect(detach).toHaveBeenCalledTimes(1)

    const seen: number[] = []
    await boostVideoBrowserPriority(browser, {
      platform: 'darwin',
      runTaskpolicy: async (pid) => {
        seen.push(pid)
      },
      setOsPriority: () => {
        throw new Error('EACCES')
      },
    })
    expect(seen).toEqual([process.pid, 1000, 1001])
  })

  it('returns empty array when CDP browser session is unavailable', async () => {
    const browser = {
      newBrowserCDPSession: async () => {
        throw new Error('unsupported')
      },
    } as unknown as Browser
    expect(await collectBrowserPids(browser)).toEqual([])
  })
})
