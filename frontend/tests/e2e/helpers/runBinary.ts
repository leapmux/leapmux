/**
 * The LeapMux executable that one end-to-end run starts every process from.
 *
 * `task build-backend` writes the binary at the repository root, and each
 * other `task` pipeline that builds the backend replaces that file. Each
 * pipeline compiles whatever source the tree holds at that moment.
 *
 * A process that started before such a rebuild keeps the old build, so the
 * shared hub does not change. Each process that starts from the root path after
 * the rebuild runs the new build: the private hub of a spec, a worker, or a CLI
 * call. The run then tests two builds at the same time.
 *
 * The launcher copies the build output into the run directory right after the
 * build, and global setup gives only that copy to the specs. A later rebuild of
 * the root binary then cannot reach the run.
 *
 * This module imports no other helper, because the launcher imports it before a
 * run and its state exist.
 */
import { constants, copyFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'

/** The file name of the LeapMux executable, at the repository root and in a run directory. */
export const LEAPMUX_BINARY_NAME = process.platform === 'win32'
  ? 'leapmux.exe'
  : 'leapmux'

/** The file name of the LeapMux Computer Use companion binary, at the repository root and in a run directory. */
export const LEAPMUX_COMPUTER_BINARY_NAME = process.platform === 'win32'
  ? 'leapmux-computer-use.exe'
  : 'leapmux-computer-use'

/** Where the run that owns `runDir` keeps its copy of the LeapMux executable. */
export function runBinaryPath(runDir: string): string {
  return join(runDir, LEAPMUX_BINARY_NAME)
}

/** Where the run that owns `runDir` keeps its copy of the LeapMux Computer Use companion binary. */
export function runComputerBinaryPath(runDir: string): string {
  return join(runDir, LEAPMUX_COMPUTER_BINARY_NAME)
}

/**
 * Copy a build output to `target`, and return `target`.
 *
 * A copy, not a link. A hard link shares the file that a rebuild rewrites in
 * place, and a symbolic link follows the file that a rebuild renames over the
 * old one. `COPYFILE_FICLONE` makes a copy-on-write clone where the file system
 * supports one, so the copy costs no time and no space on APFS and Btrfs, and it
 * falls back to a byte copy elsewhere. The copy keeps the permissions of the
 * build output, which include the executable bit.
 *
 * `COPYFILE_EXCL`, because the run directory is new. A file at the target means
 * that something else wrote there, so fail rather than replace it.
 */
function copyBuildOutput(buildOutput: string, target: string): string {
  copyFileSync(buildOutput, target, constants.COPYFILE_EXCL | constants.COPYFILE_FICLONE)
  return target
}

/** Copy the built `leapmux` executable into the run or shard directory, and return the path of the copy. */
export function copyRunBinary(buildOutput: string, runDir: string): string {
  return copyBuildOutput(buildOutput, runBinaryPath(runDir))
}

/** Copy the built `leapmux-computer-use` companion into the run or shard directory beside `leapmux`. */
export function copyRunComputerBinary(buildOutput: string, runDir: string): string {
  return copyBuildOutput(buildOutput, runComputerBinaryPath(runDir))
}
