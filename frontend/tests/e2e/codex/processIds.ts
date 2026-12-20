import { expect } from '@playwright/test'
import { listProcesses, withDescendants } from '../helpers/processTree'

/**
 * The codex app-server processes that one private Worker owns, as pids. The
 * startup wrapper's own launcher also includes `app-server` in its command, so a
 * row under the wrapper directory is the wrapper, not a runtime.
 */
export function codexProcessIds(workerDataDir: string, wrapperDirectory: string): number[] {
  const rows = listProcesses()
  const worker = rows.find(row => row.command.includes(workerDataDir))
  if (!worker)
    throw new Error(`The private Worker of ${workerDataDir} is absent from the process table.`)
  const owned = new Set(withDescendants(rows, [worker.pid]))
  return rows
    .filter(row => owned.has(row.pid) && row.command.includes('app-server') && !row.command.includes(wrapperDirectory))
    .map(row => row.pid)
    .sort((a, b) => a - b)
}

/** Require exactly one codex process and return its pid. */
export function singleCodexPid(workerDataDir: string, wrapperDirectory: string): number {
  const pids = codexProcessIds(workerDataDir, wrapperDirectory)
  expect(pids, 'the tab owns exactly one codex process').toHaveLength(1)
  return pids[0]!
}
