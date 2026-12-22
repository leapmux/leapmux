import type { CommandProcess } from './e2eCommandProcess'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { finishCleanupInOrder, withCleanup } from '../tests/e2e/helpers/cleanup'
import { stopTrackedProcesses } from '../tests/e2e/helpers/processRegistry'
import { runCommand } from './e2eCommand'
import { removeRecordedContainers } from './siteSshHost'

/** The environment variable that gives the supervised generator its run directory. */
export const SITE_MEDIA_RUN_DIR_ENV = 'LEAPMUX_SITE_MEDIA_RUN_DIR'

export interface SiteMediaSupervision {
  /** The directory that receives the run directory. */
  runParent: string
  /** Aborting the signal stops the generator. Its reason is the exit code to report, such as 130 for SIGINT. */
  stop: AbortSignal
}

/**
 * Run the site media generator in a child process, and stop everything that it started, however it ends.
 *
 * The generator's own cleanup does not run when a signal or a crash ends its process. Its children (the suite
 * server, the second Worker, and sshtestd) record themselves in the run directory, and so do its SSH remote
 * homes, whose remote Workers detach from every process group. The child runs in a private process group, so a
 * stop reaches its whole tree. After the child ends, stopTrackedProcesses stops what the records hold, as the
 * E2E launcher does after a run. Docker runs the containers of the run outside that tree, so the supervisor
 * removes the containers that the run recorded too (siteSshHost.ts). The supervisor then removes the run
 * directory.
 */
export async function superviseSiteMedia(command: string, args: string[], supervision: SiteMediaSupervision): Promise<number> {
  const runDir = mkdtempSync(join(supervision.runParent, 'lm-docs-'))
  let child: CommandProcess | undefined
  // runCommand awaits the same stop and reports its failure, so this call only starts it.
  const stopChild = () => {
    void child?.stop().catch(() => {})
  }
  supervision.stop.addEventListener('abort', stopChild, { once: true })
  try {
    const code = await withCleanup(
      () => runCommand(command, args, {
        env: { ...process.env, [SITE_MEDIA_RUN_DIR_ENV]: runDir },
      }, {
        ownership: { ownTree: true },
        observe: (owned) => {
          child = owned
          if (supervision.stop.aborted)
            stopChild()
        },
      }),
      () => finishCleanupInOrder([
        () => stopTrackedProcesses(runDir),
        () => removeRecordedContainers(runDir),
        () => rmSync(runDir, { recursive: true, force: true }),
      ]),
    )
    if (!supervision.stop.aborted)
      return code
    const reason: unknown = supervision.stop.reason
    return typeof reason === 'number'
      ? reason
      : 1
  }
  finally {
    supervision.stop.removeEventListener('abort', stopChild)
  }
}
