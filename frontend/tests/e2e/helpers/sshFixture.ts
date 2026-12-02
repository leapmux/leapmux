import type { ChildProcess } from 'node:child_process'
import type { DevServerHandle } from './devServer'
import { execFileSync } from 'node:child_process'
import { chmodSync, existsSync, mkdirSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { WorkerSystemService } from '../../../src/generated/proto/leapmux/v1/worker_system_pb'
import { sleep } from '../../../src/lib/sleep'
import { API_POLL_INTERVAL_MS, getTestChannel } from './api'
import { cleanupOnFailure, finishCleanup } from './cleanup'
import { startDevServer, stopDevServer } from './devServer'
import { stopProcess } from './process'
import { spawnTestProcess } from './processRegistry'
import { createTestDirectory } from './runDirectory'
import { getGlobalState } from './server'
import { initGitRepo } from './worktree'

const HELPERS_DIR = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(HELPERS_DIR, '..', '..', '..', '..')
const SSHTESTD_NAME = process.platform === 'win32'
  ? 'sshtestd.exe'
  : 'sshtestd'

interface ReadyPayload {
  addr: string
  control_url: string
  host_key_fingerprint: string
  key_path: string
  remote_home: string
  user: string
}

export interface SshTestDaemonOptions {
  /** Dedicated work directory that holds the compiled sshtestd, remoteHome, and disposable SSH files. */
  workDir: string
  /** Path to the pre-built leapmux binary uploaded by gateway Workers and used to stop detached daemons. */
  binaryPath: string
  /** Environment variables forwarded into remote SSH exec sessions (HOME is always replaced with remoteHome). */
  agentEnv?: Record<string, string>
  /** SSH username accepted by sshtestd (default: "testuser"). */
  user?: string
  /** Concrete Host aliases written into disposable ssh_config (default: ["gpu-box", "staging-box"]). */
  aliases?: readonly string[]
  /** When true, each alias gets its own HostKeyAlias (<alias>.internal) so aliases have independent known_hosts entries. */
  distinctHostKeyAliases?: boolean
  /** Repository directory name created inside remoteHome (default: "repo"). */
  repoName?: string
  /** Optional directory where the child PID registry file lives (defaults to workDir). */
  trackDir?: string
  /** When true, writes minimal .zshrc and .bashrc in remoteHome so remote PTY prompts never leak the local machine name. */
  cleanShellPrompt?: boolean
}

export interface SshTestDaemonPacing {
  /** Artificial delay in ms injected before each SSH handshake. */
  handshakeDelayMs?: number
  /** Artificial delay in ms injected before each remote exec starts. */
  execDelayMs?: number
}

export interface SshTestDaemonHandle {
  /** Loopback host:port where sshtestd listens. */
  addr: string
  /** SSH username configured in sshtestd. */
  sshUser: string
  /** Initial Ed25519 SHA-256 host key fingerprint reported by sshtestd. */
  hostKeyFingerprint: string
  /** Path to the disposable OpenSSH config file (never developer ~/.ssh/config). */
  sshConfigPath: string
  /** Path to the disposable OpenSSH known_hosts file (never developer ~/.ssh/known_hosts). */
  knownHostsPath: string
  /** Remote HOME directory served by sshtestd. */
  remoteHome: string
  /** Initialized Git repository inside remoteHome with committed and modified files. */
  remoteRepoDir: string
  /** Environment variables to pass to a gateway Worker so it uses this disposable SSH fixture. */
  workerEnv: Record<string, string>
  /** Rotate the sshtestd host key via its loopback control endpoint and return the new fingerprint. */
  rotateHostKey: () => Promise<string>
  /** Configure optional test-only SSH handshake/exec pacing via sshtestd's control endpoint. */
  setPacing: (pacing: SshTestDaemonPacing) => Promise<void>
  /** Close all active client TCP connections (such as persisted ControlMaster sockets). */
  disconnectAll: () => Promise<void>
  /** Remove cached remote LeapMux binaries under remoteHome so the next connect uploads fresh. */
  clearRemoteBinaryCache: () => void
  /** Truncate the disposable known_hosts file so subsequent connections trigger first-contact TOFU. */
  resetKnownHosts: () => void
  /** Write a disposable OpenSSH config file pointing the given aliases at this sshtestd instance. */
  writeConfigForAliases: (configPath: string, aliases: readonly string[]) => void
  /** Stop sshtestd without stopping detached remote Workers yet. */
  stopDaemon: () => Promise<void>
  /** Stop any detached remote Worker daemons spawned inside remoteHome. */
  stopDetachedWorkers: () => void
  /** Stop sshtestd and any detached remote Workers (does not delete workDir). */
  stop: () => Promise<void>
}

export interface SshFixtureHandle extends DevServerHandle {
  /** Primary SSH config alias pointing at the in-process sshtestd instance. */
  alias: string
  /** Secondary SSH config alias pointing at the same sshtestd instance for offline/bridge flows. */
  secondaryAlias: string
  /** Initial Ed25519 SHA-256 host key fingerprint reported by sshtestd. */
  hostKeyFingerprint: string
  /** Path to the disposable OpenSSH config file (never developer ~/.ssh/config). */
  sshConfigPath: string
  /** Path to the disposable OpenSSH known_hosts file (never developer ~/.ssh/known_hosts). */
  knownHostsPath: string
  /** Remote HOME directory served by sshtestd. */
  remoteHome: string
  /** Initialized Git repository inside remoteHome with committed and modified files. */
  remoteRepoDir: string
  /** SSH username configured in sshtestd. */
  sshUser: string
  /** Rotate the sshtestd host key via its loopback control endpoint and return the new fingerprint. */
  rotateHostKey: () => Promise<string>
  /** Write a disposable OpenSSH config file pointing the given aliases at this sshtestd instance. */
  writeConfigForAliases: (configPath: string, aliases: readonly string[]) => void
  /** Stop the dev server, sshtestd, and delete all disposable directories. */
  stop: () => Promise<void>
}

/**
 * Poll the given Worker over an encrypted channel until `GetWorkerSystemInfo`
 * reports `sshHostsEnabled: true`.
 */
export async function waitForWorkerSshEnabled(hubUrl: string, adminToken: string, workerId: string): Promise<void> {
  const deadline = Date.now() + 30_000
  let lastError: unknown
  while (true) {
    try {
      const channel = await getTestChannel(hubUrl, adminToken)
      const info = await channel.callWorker(workerId, WorkerSystemService.method.getWorkerSystemInfo, {})
      if (info.sshHostsEnabled)
        return
      lastError = new Error(`Worker ${workerId} reported sshHostsEnabled=false`)
    }
    catch (err) {
      lastError = err
    }
    if (Date.now() >= deadline)
      throw new Error(`Worker ${workerId} did not report sshHostsEnabled=true within 30s`, { cause: lastError })
    await sleep(API_POLL_INTERVAL_MS)
  }
}

function buildSshTestDaemonBinary(workDir: string): string {
  // Build into a private per-fixture path so parallel Playwright workers never
  // race on a shared file and Go's build cache always rebuilds after edits
  // under backend/sshworker/sshtest/.
  const outPath = join(workDir, SSHTESTD_NAME)
  execFileSync('go', [
    'build',
    '-o',
    outPath,
    './sshworker/sshtest/cmd/sshtest',
  ], {
    cwd: join(REPO_ROOT, 'backend'),
    stdio: 'pipe',
  })
  return outPath
}

function collectRuntimeLockDirs(rootDir: string, maxDepth = 6): string[] {
  const dirs: string[] = []
  function walk(dir: string, depth: number): void {
    if (depth > maxDepth || !existsSync(dir))
      return
    let entries
    try {
      entries = readdirSync(dir, { withFileTypes: true })
    }
    catch {
      return
    }
    for (const entry of entries) {
      if (entry.isFile() && entry.name === 'runtime.lock') {
        dirs.push(dir)
      }
      else if (entry.isDirectory()) {
        walk(join(dir, entry.name), depth + 1)
      }
    }
  }
  walk(rootDir, 0)
  return dirs
}

function stopDetachedRemoteWorkers(binaryPath: string, remoteHome: string): void {
  const leapmuxShareDir = join(remoteHome, '.local', 'share', 'leapmux')
  for (const dataDir of collectRuntimeLockDirs(leapmuxShareDir)) {
    try {
      execFileSync(binaryPath, [
        'daemon',
        'worker',
        'stop',
        '--data-dir',
        dataDir,
      ], {
        stdio: 'pipe',
        timeout: 15_000,
      })
    }
    catch {
      // Best effort: the daemon may already have exited cleanly.
    }
  }
}

function createRemoteGitRepo(remoteHome: string, repoName = 'repo'): string {
  const repoDir = join(remoteHome, repoName)
  mkdirSync(repoDir, { recursive: true })
  initGitRepo(repoDir)
  if (repoName === 'ml-service') {
    writeFileSync(join(repoDir, 'train.py'), 'def train_epoch(batch_size: int = 64) -> float:\n    return 0.042\n')
    writeFileSync(join(repoDir, 'config.yaml'), 'model: resnet50\nbatch_size: 64\nprecision: bf16\n')
    execFileSync('git', ['add', '.'], { cwd: repoDir, stdio: 'pipe' })
    execFileSync('git', ['commit', '-m', 'initial training config'], { cwd: repoDir, stdio: 'pipe' })
    writeFileSync(join(repoDir, 'config.yaml'), 'model: resnet50\nbatch_size: 128\nprecision: bf16\n')
    return repoDir
  }
  writeFileSync(join(repoDir, 'README.md'), '# Remote SSH Repo\n\nCommitted baseline.\n')
  writeFileSync(join(repoDir, 'notes.txt'), 'original remote line\n')
  execFileSync('git', ['add', '.'], { cwd: repoDir, stdio: 'pipe' })
  execFileSync('git', ['commit', '-m', 'initial commit'], { cwd: repoDir, stdio: 'pipe' })
  // Leave an unstaged modification so Git status and file diffs show live changes.
  writeFileSync(join(repoDir, 'notes.txt'), 'original remote line\nmodified on remote ssh host\n')
  return repoDir
}

function readReadyLine(proc: ChildProcess): Promise<ReadyPayload> {
  return new Promise((resolveReady, rejectReady) => {
    let stdoutBuf = ''
    let stderrBuf = ''
    let settled = false
    let timer: ReturnType<typeof setTimeout> | undefined

    function onStdout(chunk: string) {
      stdoutBuf += chunk
      const nl = stdoutBuf.indexOf('\n')
      if (nl < 0)
        return
      const line = stdoutBuf.slice(0, nl).trim()
      try {
        const parsed = JSON.parse(line) as ReadyPayload
        if (!parsed.addr || !parsed.control_url || !parsed.host_key_fingerprint) {
          finish(new Error(`sshtestd emitted incomplete readiness payload: ${line}`))
          return
        }
        finish(undefined, parsed)
      }
      catch (parseErr) {
        finish(new Error(`sshtestd emitted invalid JSON: ${line}`, { cause: parseErr }))
      }
    }

    function onStderr(chunk: string) {
      stderrBuf += chunk
    }

    function onError(err: Error) {
      finish(err)
    }

    function onExit(code: number | null, signal: NodeJS.Signals | null) {
      finish(new Error(`sshtestd exited before ready: code=${code ?? 'none'} signal=${signal ?? 'none'}\nstderr: ${stderrBuf}`))
    }

    function finish(err?: Error, payload?: ReadyPayload) {
      if (settled)
        return
      settled = true
      if (timer !== undefined)
        clearTimeout(timer)
      proc.stdout?.off('data', onStdout)
      proc.stderr?.off('data', onStderr)
      proc.off('error', onError)
      proc.off('exit', onExit)
      proc.stdout?.resume()
      proc.stderr?.resume()
      if (err)
        rejectReady(err)
      else
        resolveReady(payload!)
    }

    timer = setTimeout(() => {
      finish(new Error(`sshtestd did not emit readiness JSON within 30s\nstdout: ${stdoutBuf}\nstderr: ${stderrBuf}`))
    }, 30_000)

    proc.stdout?.setEncoding('utf8').on('data', onStdout)
    proc.stderr?.setEncoding('utf8').on('data', onStderr)
    proc.once('error', onError)
    proc.once('exit', onExit)
  })
}

function writeDisposableSshConfig(
  configPath: string,
  knownHostsPath: string,
  ready: ReadyPayload,
  aliases: readonly string[],
  distinctHostKeyAliases = false,
): void {
  const sep = ready.addr.lastIndexOf(':')
  const host = ready.addr.slice(0, sep)
  const port = ready.addr.slice(sep + 1)
  const blocks = aliases.map((alias) => {
    const lines = [
      `Host ${alias}`,
      `  HostName ${host}`,
      `  Port ${port}`,
      `  User ${ready.user}`,
      `  IdentityFile "${ready.key_path}"`,
      '  IdentitiesOnly yes',
      '  BatchMode yes',
      '  ControlMaster no',
      `  UserKnownHostsFile "${knownHostsPath}"`,
    ]
    if (distinctHostKeyAliases)
      lines.push(`  HostKeyAlias ${alias}.internal`)
    lines.push('')
    return lines.join('\n')
  })
  writeFileSync(configPath, blocks.join('\n'), { mode: 0o600 })
}

/**
 * Start a standalone in-process OpenSSH test daemon (`sshtestd`) with a
 * disposable `ssh_config`, `known_hosts`, and isolated `remoteHome` repository.
 * Shared by both E2E specs (`startSshFixture`) and the site media generator.
 */
export async function startSshTestDaemon(options: SshTestDaemonOptions): Promise<SshTestDaemonHandle> {
  const workDir = options.workDir
  mkdirSync(workDir, { recursive: true })
  const remoteHome = join(workDir, 'remote-home')
  const sshConfigPath = join(workDir, 'ssh_config')
  const knownHostsPath = join(workDir, 'known_hosts')
  const keyOutPath = join(workDir, 'id_ed25519')
  const envFilePath = join(workDir, 'agent-env.json')
  const aliases = options.aliases ?? ['gpu-box', 'staging-box']
  const sshUser = options.user ?? 'testuser'
  const distinctHostKeyAliases = options.distinctHostKeyAliases ?? false

  let sshtestdProc: ChildProcess | undefined

  const stopDetachedWorkers = () => {
    stopDetachedRemoteWorkers(options.binaryPath, remoteHome)
  }

  const stopDaemon = async () => {
    if (sshtestdProc)
      await stopProcess(sshtestdProc)
  }

  const stop = async () => {
    try {
      await stopDaemon()
    }
    finally {
      stopDetachedWorkers()
    }
  }

  return cleanupOnFailure(async () => {
    const sshtestdBin = buildSshTestDaemonBinary(workDir)
    mkdirSync(remoteHome, { recursive: true })
    const remoteRepoDir = createRemoteGitRepo(remoteHome, options.repoName ?? 'repo')
    if (options.cleanShellPrompt) {
      const promptHost = aliases[0] ?? 'devbox'
      writeFileSync(join(remoteHome, '.zshrc'), `PROMPT='dev@${promptHost} %1~ %# '\nunset RPROMPT\n`, { mode: 0o644 })
      writeFileSync(join(remoteHome, '.bashrc'), `PS1='dev@${promptHost} \\W $ '\n`, { mode: 0o644 })
      writeFileSync(join(remoteHome, '.bash_profile'), '[ -f ~/.bashrc ] && . ~/.bashrc\n', { mode: 0o644 })
    }
    const resetKnownHosts = () => {
      writeFileSync(knownHostsPath, '', { mode: 0o600 })
      if (process.platform !== 'win32')
        chmodSync(knownHostsPath, 0o600)
    }
    resetKnownHosts()

    const forwardedEnv: Record<string, string> = {}
    for (const [k, v] of Object.entries(options.agentEnv ?? {})) {
      const upper = k.toUpperCase()
      if (upper === 'HOME' || upper === 'ZDOTDIR')
        continue
      forwardedEnv[k] = v
    }
    forwardedEnv.ZDOTDIR = remoteHome
    writeFileSync(envFilePath, JSON.stringify(forwardedEnv, null, 2), { mode: 0o600 })

    sshtestdProc = spawnTestProcess(sshtestdBin, [
      '--remote-home',
      remoteHome,
      '--env-file',
      envFilePath,
      '--key-out',
      keyOutPath,
      '--user',
      sshUser,
    ], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: process.env,
    }, options.trackDir ?? workDir)

    const ready = await readReadyLine(sshtestdProc)
    writeDisposableSshConfig(sshConfigPath, knownHostsPath, ready, aliases, distinctHostKeyAliases)

    const rotateHostKey = async (): Promise<string> => {
      const response = await fetch(`${ready.control_url}/rotate-host-key`, { method: 'POST' })
      if (!response.ok)
        throw new Error(`POST /rotate-host-key failed with HTTP ${response.status}: ${await response.text()}`)
      const body = await response.json() as { host_key_fingerprint?: string }
      if (!body.host_key_fingerprint)
        throw new Error('POST /rotate-host-key returned no host_key_fingerprint')
      return body.host_key_fingerprint
    }

    const setPacing = async (pacing: SshTestDaemonPacing): Promise<void> => {
      const response = await fetch(`${ready.control_url}/pacing`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          handshake_delay_ms: Math.max(0, Math.round(pacing.handshakeDelayMs ?? 0)),
          exec_delay_ms: Math.max(0, Math.round(pacing.execDelayMs ?? 0)),
        }),
      })
      if (!response.ok)
        throw new Error(`POST /pacing failed with HTTP ${response.status}: ${await response.text()}`)
    }

    const disconnectAll = async (): Promise<void> => {
      const response = await fetch(`${ready.control_url}/disconnect-all`, { method: 'POST' })
      if (!response.ok)
        throw new Error(`POST /disconnect-all failed with HTTP ${response.status}: ${await response.text()}`)
    }

    const clearRemoteBinaryCache = (): void => {
      rmSync(join(remoteHome, '.local', 'share', 'leapmux', 'ssh-worker', 'bin'), {
        recursive: true,
        force: true,
      })
    }

    const writeConfigForAliases = (configPath: string, nextAliases: readonly string[]): void => {
      writeDisposableSshConfig(configPath, knownHostsPath, ready, nextAliases, distinctHostKeyAliases)
    }

    return {
      addr: ready.addr,
      sshUser: ready.user,
      hostKeyFingerprint: ready.host_key_fingerprint,
      sshConfigPath,
      knownHostsPath,
      remoteHome,
      remoteRepoDir,
      workerEnv: {
        LEAPMUX_SSH_WORKER_BINARY: options.binaryPath,
        LEAPMUX_SSH_CONFIG: sshConfigPath,
        LEAPMUX_SSH_KNOWN_HOSTS: knownHostsPath,
      },
      rotateHostKey,
      setPacing,
      disconnectAll,
      clearRemoteBinaryCache,
      resetKnownHosts,
      writeConfigForAliases,
      stopDaemon,
      stopDetachedWorkers,
      stop,
    }
  }, stop)
}

/**
 * Start a private in-process OpenSSH server (`sshtestd`) and an isolated
 * `leapmux daemon dev` Hub pointing exclusively at disposable `ssh_config` and
 * `known_hosts` files and the pre-built E2E binary (`LEAPMUX_SSH_WORKER_BINARY`).
 *
 * Remote exec inherits `agentEnv` (except `HOME`) so remote coding agents talk
 * solely to the E2E mock model server and never hit external networks.
 */
export async function startSshFixture(): Promise<SshFixtureHandle> {
  const globalState = getGlobalState()
  const workDir = createTestDirectory('leapmux-ssh-e2e-')
  const alias = 'gpu-box'
  const secondaryAlias = 'staging-box'

  let daemon: SshTestDaemonHandle | undefined
  let devServer: DevServerHandle | undefined

  const cleanup = async () => {
    // Stop the gateway dev server and sshtestd first so no active reconnect
    // loop or SSH session can spawn a replacement remote Worker after teardown
    // stops existing detached Workers. Always stop detached Workers and remove
    // workDir even if stopping either process fails.
    try {
      await finishCleanup([
        devServer
          ? stopDevServer(devServer)
          : Promise.resolve(),
        daemon
          ? daemon.stopDaemon()
          : Promise.resolve(),
      ])
    }
    finally {
      try {
        daemon?.stopDetachedWorkers()
      }
      finally {
        rmSync(workDir, { recursive: true, force: true })
      }
    }
  }

  return cleanupOnFailure(async () => {
    daemon = await startSshTestDaemon({
      workDir,
      trackDir: globalState.tmpDir,
      binaryPath: globalState.binaryPath,
      agentEnv: globalState.agentEnv,
      aliases: [alias, secondaryAlias],
    })

    devServer = await startDevServer({
      dataDirPrefix: 'leapmux-e2e-ssh-hub',
      env: daemon.workerEnv,
    })
    await waitForWorkerSshEnabled(devServer.hubUrl, devServer.adminToken, devServer.workerId)

    return {
      ...devServer,
      alias,
      secondaryAlias,
      hostKeyFingerprint: daemon.hostKeyFingerprint,
      sshConfigPath: daemon.sshConfigPath,
      knownHostsPath: daemon.knownHostsPath,
      remoteHome: daemon.remoteHome,
      remoteRepoDir: daemon.remoteRepoDir,
      sshUser: daemon.sshUser,
      rotateHostKey: daemon.rotateHostKey,
      writeConfigForAliases: daemon.writeConfigForAliases,
      stop: cleanup,
    }
  }, cleanup)
}
