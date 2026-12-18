import { chmodSync, lstatSync, readdirSync, rmSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Delete `directory` and everything in it. An absent directory is no error.
 *
 * An agent can leave a directory without write permission: Codewhale 0.10 takes it from each directory of its bundled
 * plugins. Unix refuses to unlink an entry of such a directory, and a plain recursive `rmSync` then fails with EACCES or
 * ENOTEMPTY. The second attempt gives each directory its owner's permissions back first. `lstat` keeps a symbolic link
 * from leading outside `directory`.
 */
export function removeTree(directory: string): void {
  try {
    rmSync(directory, { recursive: true, force: true })
  }
  catch {
    openDirectories(directory)
    rmSync(directory, { recursive: true, force: true })
  }
}

function openDirectories(directory: string): void {
  if (!lstatSync(directory).isDirectory())
    return
  chmodSync(directory, 0o700)
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    if (entry.isDirectory())
      openDirectories(join(directory, entry.name))
  }
}
