import { prepareWindowsCommandJobAssembly } from './windowsCommandJob'

/**
 * Pre-compile the cached Windows command-job helper assembly once before
 * Vitest launches parallel workers so cold Windows CI runners do not contend
 * on concurrent first-use PowerShell Add-Type compilations.
 */
export default function setup(): void {
  prepareWindowsCommandJobAssembly()
}
