import { spawnSync } from 'node:child_process'
import { chmodSync, writeFileSync } from 'node:fs'
import process from 'node:process'

/**
 * Write a program file that a later spawn can start immediately.
 *
 * The Vitest Node projects run on worker threads, which share one process. A
 * `writeFileSync` in one thread holds the destination open for writing, and a
 * spawn in another thread forks that process and inherits the descriptor.
 * Linux then refuses to execute the file with `ETXTBSY` until the child
 * reaches exec, even after the writer has closed its own descriptor. A rename
 * does not help, because the inherited copy still refers to the same inode.
 *
 * Writing through a child keeps the write descriptor out of this process, so
 * a concurrent fork cannot inherit it. The child is this Node executable, not
 * a PATH lookup, because some tests replace PATH. Windows has no `ETXTBSY`.
 */
export function writeExecutable(path: string, source: string, mode = 0o755): void {
  if (process.platform === 'win32') {
    writeFileSync(path, source, { mode })
    // The mode of `writeFileSync` applies only to a new file.
    chmodSync(path, mode)
    return
  }
  const result = spawnSync(process.execPath, [
    '--input-type=commonjs',
    '-e',
    'const fs = require("node:fs"); fs.writeFileSync(process.argv[1], fs.readFileSync(0), { mode: Number(process.argv[2]) }); fs.chmodSync(process.argv[1], Number(process.argv[2]));',
    path,
    String(mode),
  ], {
    input: source,
    encoding: 'utf8',
  })
  if (result.error)
    throw result.error
  if (result.status !== 0) {
    throw new Error(`Could not write executable ${path}: ${result.stderr.trim() || `exit ${result.status}`}`)
  }
}
