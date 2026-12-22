/**
 * The real Linux machine of the remote-workers clip: a Docker container that runs OpenSSH and holds a git
 * checkout, with no LeapMux installed. LeapMux connects to it as to any SSH machine. It verifies the host key,
 * uploads a Linux build of this checkout (`task build-backend-linux`), and starts a remote Worker there.
 *
 * The bundled Local Worker reads its SSH settings from three fixture files, which LEAPMUX_SSH_CONFIG,
 * LEAPMUX_SSH_KNOWN_HOSTS, and LEAPMUX_SSH_WORKER_BINARY give. The Worker reads each one again on every
 * connection, so useSshEnvironment points all three at this machine for the length of the clip.
 */
import { execFile } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { appendFileSync, existsSync, readFileSync, readlinkSync, renameSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { connect } from 'node:net'
import { dirname, join, resolve } from 'node:path'
import { promisify } from 'node:util'

const execFileAsync = promisify(execFile)

const ROOT = resolve(import.meta.dirname, '../..')

/** The Linux build of this checkout that `task build-backend-linux` writes, for the host's CPU architecture. */
export const LINUX_WORKER_BINARY = resolve(ROOT, '.tmp/site-media/leapmux-linux')

/**
 * The file in the run directory that lists the containers of the run, one ID per line. The supervisor removes
 * them when a signal or a crash ends the generator (siteMediaSupervisor.ts).
 */
const CONTAINER_RECORD = 'docker-containers.txt'

/**
 * A minimal Debian server: OpenSSH, git, and a checkout with one uncommitted change. `dev` signs in with the
 * key that the container receives in AUTHORIZED_KEY. The package installation generates the host keys, so every
 * container of the image shows the same fingerprint.
 *
 * The password field `*` disables password sign-in without locking the account: sshd refuses even a key
 * sign-in to an account whose password field starts with `!`, which is what useradd writes.
 */
export const SSH_HOST_DOCKERFILE = String.raw`FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server git \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /run/sshd \
 && useradd --create-home --shell /bin/bash dev \
 && usermod -p '*' dev \
 && printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no' 'PermitRootLogin no' 'AllowUsers dev' > /etc/ssh/sshd_config.d/site-media.conf \
 && printf '%s\n' '#!/bin/sh' 'set -eu' \
   'install -d -m 700 -o dev -g dev /home/dev/.ssh' \
   'printf "%s\n" "$AUTHORIZED_KEY" > /home/dev/.ssh/authorized_keys' \
   'chown dev:dev /home/dev/.ssh/authorized_keys' \
   'chmod 600 /home/dev/.ssh/authorized_keys' \
   'exec /usr/sbin/sshd -D -e' > /usr/local/bin/site-media-entrypoint \
 && chmod 755 /usr/local/bin/site-media-entrypoint
USER dev
WORKDIR /home/dev
RUN git config --global user.name 'Dev' \
 && git config --global user.email 'dev@example.com' \
 && git init -q -b main ml-service \
 && cd ml-service \
 && printf '%s\n' 'def train_epoch(batch_size: int = 64) -> float:' '    return 0.042' > train.py \
 && printf '%s\n' 'model: resnet50' 'batch_size: 64' 'precision: bf16' > config.yaml \
 && git add . \
 && git commit -q -m 'Train ResNet-50 in bf16' \
 && sed -i 's/batch_size: 64/batch_size: 128/' config.yaml
USER root
ENTRYPOINT ["/usr/local/bin/site-media-entrypoint"]
`

/** The image tag changes with the Dockerfile, so an edit builds a new image and an unchanged one reuses it. */
export function sshHostImageTag(dockerfile: string = SSH_HOST_DOCKERFILE): string {
  return `leapmux-site-media-ssh:${createHash('sha256').update(dockerfile).digest('hex').slice(0, 12)}`
}

/** The ssh_config block with which the gateway reaches the container. */
export function sshHostConfig(host: { alias: string, user: string, port: number, identityFile: string, knownHostsPath: string }): string {
  return [
    `Host ${host.alias}`,
    '  HostName 127.0.0.1',
    `  Port ${host.port}`,
    `  User ${host.user}`,
    `  IdentityFile "${host.identityFile}"`,
    '  IdentitiesOnly yes',
    '  IdentityAgent none',
    `  UserKnownHostsFile "${host.knownHostsPath}"`,
    // The port changes with each container, and the host key does not, so the key is stored under the alias.
    `  HostKeyAlias ${host.alias}`,
    '',
  ].join('\n')
}

/** Parse the output of `docker port <container> 22/tcp`, such as `127.0.0.1:55001`. */
export function parsePublishedPort(output: string): number {
  const match = /^127\.0\.0\.1:(\d+)$/m.exec(output.trim())
  const port = match
    ? Number(match[1])
    : Number.NaN
  if (!Number.isInteger(port) || port <= 0 || port > 65_535)
    throw new Error(`Docker did not publish the SSH port of the container on 127.0.0.1: ${JSON.stringify(output)}`)
  return port
}

async function docker(args: string[], options: { input?: string } = {}): Promise<string> {
  const child = execFileAsync('docker', args, { maxBuffer: 64 * 1024 * 1024 })
  if (options.input !== undefined) {
    child.child.stdin?.end(options.input)
  }
  try {
    const { stdout } = await child
    return stdout
  }
  catch (error) {
    const stderr = (error as { stderr?: string }).stderr?.trim()
    throw new Error(`docker ${args[0]} failed${stderr
      ? `: ${stderr}`
      : ''}`, { cause: error })
  }
}

/** Fail with a message that states the requirement when the Docker daemon is not reachable. */
async function requireDocker(): Promise<void> {
  try {
    await execFileAsync('docker', ['version', '--format', '{{.Server.Version}}'])
  }
  catch (error) {
    throw new Error('The remote-workers clip runs a Linux SSH host in Docker. Start Docker, or leave out the `workers` clip.', { cause: error })
  }
}

/** Build the image unless Docker already holds the tag of the current Dockerfile. */
async function ensureImage(tag: string): Promise<void> {
  const existing = await docker(['images', '--quiet', tag])
  if (existing.trim() !== '')
    return
  console.log(`Building the SSH host image ${tag} ...`)
  await docker(['build', '--tag', tag, '-'], { input: SSH_HOST_DOCKERFILE })
}

/** Wait until sshd sends its identification line, which it sends only after it accepts connections. */
async function waitForSshBanner(port: number, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs
  let lastError: unknown
  while (Date.now() < deadline) {
    try {
      await new Promise<void>((resolveBanner, rejectBanner) => {
        const socket = connect({ host: '127.0.0.1', port })
        socket.setTimeout(2_000)
        socket.once('data', (chunk) => {
          socket.destroy()
          if (chunk.toString('latin1').startsWith('SSH-2.0-'))
            resolveBanner()
          else
            rejectBanner(new Error(`unexpected banner ${JSON.stringify(chunk.toString('latin1').slice(0, 40))}`))
        })
        socket.once('timeout', () => {
          socket.destroy()
          rejectBanner(new Error('no banner within 2 s'))
        })
        socket.once('error', rejectBanner)
        socket.once('close', () => rejectBanner(new Error('the connection closed before the banner')))
      })
      return
    }
    catch (error) {
      lastError = error
      await new Promise(resolveDelay => setTimeout(resolveDelay, 200))
    }
  }
  throw new Error(`sshd on 127.0.0.1:${port} did not answer within ${timeoutMs} ms`, { cause: lastError })
}

export interface DockerSshHost {
  alias: string
  user: string
  /** The ssh_config block that reaches this container. */
  sshConfig: string
  /** Remove the container. A second call does nothing. */
  stop: () => Promise<void>
}

export interface DockerSshHostOptions {
  /** The run directory. It receives the client key and the record of the container. */
  runDir: string
  /** The ssh_config alias, which is also the hostname of the container. */
  alias: string
  knownHostsPath: string
}

/** Start a new container from the SSH host image. Each call starts a machine on which LeapMux never ran. */
export async function startDockerSshHost(options: DockerSshHostOptions): Promise<DockerSshHost> {
  await requireDocker()
  const tag = sshHostImageTag()
  await ensureImage(tag)

  const identityFile = join(options.runDir, 'ssh-host-ed25519')
  if (!existsSync(identityFile)) {
    await execFileAsync('ssh-keygen', [
      '-q',
      '-t',
      'ed25519',
      '-N',
      '',
      '-C',
      'leapmux-site-media',
      '-f',
      identityFile,
    ])
  }
  const publicKey = readFileSync(`${identityFile}.pub`, 'utf8').trim()

  const name = `leapmux-site-media-${options.alias}-${randomBytes(4).toString('hex')}`
  const containerId = (await docker([
    'run',
    '--detach',
    '--rm',
    '--name',
    name,
    '--hostname',
    options.alias,
    '--publish',
    '127.0.0.1::22',
    '--env',
    `AUTHORIZED_KEY=${publicKey}`,
    tag,
  ])).trim()
  appendFileSync(join(options.runDir, CONTAINER_RECORD), `${containerId}\n`)

  let stopped = false
  const stop = async () => {
    if (stopped)
      return
    stopped = true
    await docker(['rm', '--force', containerId])
  }
  try {
    const port = parsePublishedPort(await docker(['port', containerId, '22/tcp']))
    await waitForSshBanner(port, 20_000)
    return {
      alias: options.alias,
      user: 'dev',
      sshConfig: sshHostConfig({
        alias: options.alias,
        user: 'dev',
        port,
        identityFile,
        knownHostsPath: options.knownHostsPath,
      }),
      stop,
    }
  }
  catch (error) {
    await stop().catch(() => {})
    throw error
  }
}

/**
 * Remove every container that the record of `runDir` lists. The supervisor calls this after the generator
 * ends, so it also removes the containers of a run that a signal or a crash ended. A run that started no
 * container has no record, and the call then runs no Docker command.
 */
export async function removeRecordedContainers(runDir: string): Promise<void> {
  const recordPath = join(runDir, CONTAINER_RECORD)
  if (!existsSync(recordPath))
    return
  const ids = readFileSync(recordPath, 'utf8').split('\n').map(line => line.trim()).filter(Boolean)
  if (ids.length > 0) {
    // `docker rm --force` fails for an ID that no longer exists, so list the containers that still exist.
    const existing = (await docker([
      'ps',
      '--all',
      '--quiet',
      '--no-trunc',
      ...ids.flatMap(id => ['--filter', `id=${id}`]),
    ]))
      .split('\n')
      .map(line => line.trim())
      .filter(Boolean)
    if (existing.length > 0)
      await docker(['rm', '--force', ...existing])
  }
  rmSync(recordPath, { force: true })
}

/** The fixture files from which the bundled Local Worker reads its SSH settings. */
export interface SshEnvironmentFiles {
  /** LEAPMUX_SSH_CONFIG */
  configPath: string
  /** LEAPMUX_SSH_KNOWN_HOSTS */
  knownHostsPath: string
  /** LEAPMUX_SSH_WORKER_BINARY: a symbolic link to the binary that the gateway uploads. */
  workerBinaryLink: string
}

/** Point the symbolic link at `target`. The rename replaces the link in one step. */
export function linkWorkerBinary(link: string, target: string): void {
  const next = join(dirname(link), `.next-${randomBytes(4).toString('hex')}`)
  symlinkSync(target, next)
  renameSync(next, link)
}

/**
 * Give the gateway an SSH environment for one phase of the run: the ssh_config text, an empty known_hosts, and
 * the binary that it uploads. The returned function restores the files as they were. The phases of a run do
 * not overlap, so no connection reads a half-changed environment.
 */
export function useSshEnvironment(files: SshEnvironmentFiles, environment: { sshConfig: string, workerBinary: string }): () => void {
  const savedConfig = readFileSync(files.configPath, 'utf8')
  const savedKnownHosts = readFileSync(files.knownHostsPath, 'utf8')
  const savedBinary = resolve(dirname(files.workerBinaryLink), readlinkSync(files.workerBinaryLink))
  writeFileSync(files.configPath, environment.sshConfig, { mode: 0o600 })
  writeFileSync(files.knownHostsPath, '', { mode: 0o600 })
  linkWorkerBinary(files.workerBinaryLink, environment.workerBinary)
  return () => {
    writeFileSync(files.configPath, savedConfig, { mode: 0o600 })
    writeFileSync(files.knownHostsPath, savedKnownHosts, { mode: 0o600 })
    linkWorkerBinary(files.workerBinaryLink, savedBinary)
  }
}
