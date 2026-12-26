// Exercise the shipped supervisor, the account switch, and the one-shot commands that run through it.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { setTimeout } from 'node:timers/promises'

const [image, ...extra] = process.argv.slice(2)
assert(image && !image.startsWith('-') && extra.length === 0, 'Usage: test-docker.mjs <image>')
const root = resolve(import.meta.dirname, '..')
mkdirSync(join(root, '.tmp'), { recursive: true })
const directory = mkdtempSync(join(root, '.tmp', 'docker-test-'))
const containers = []
const volumes = []
const failures = []
const deadlineMs = 30000
// The default roots of the leapmux account's files, in its home directory, which the image declares as a volume.
const configRoot = '/home/leapmux/.config/leapmux'
const dataRoot = '/home/leapmux/.local/share/leapmux'
const stateRoot = '/home/leapmux/.local/state/leapmux'

function docker(args, timeout = deadlineMs, input) {
  const result = spawnSync('docker', args, {
    encoding: 'utf8',
    timeout,
    input,
    maxBuffer: 8 * 1024 * 1024,
  })
  if (result.error || result.status !== 0)
    throw new Error(`docker ${args[0]} failed: ${result.error?.message ?? result.stderr}`)
  return (args[0] === 'logs'
    ? result.stdout + result.stderr
    : result.stdout).trim()
}

// create creates a container of the image. s6 waits S6_KILL_GRACETIME, 3 seconds by default, at the end of each
// shutdown, even when no process remains, so that wait is most of the time of a case that exits by itself. Each
// container skips it, unless keepGraceTime keeps the shutdown of the image for a case that tests the shutdown.
function create(options = [], command = [], { keepGraceTime = false } = {}) {
  const name = `leapmux-test-${randomUUID()}`
  docker([
    'create',
    '--name',
    name,
    ...(keepGraceTime
      ? []
      : ['-e', 'S6_KILL_GRACETIME=0']),
    ...options,
    image,
    ...command,
  ])
  containers.push(name)
  return name
}

function exited(name, expected) {
  assert.equal(Number(docker(['wait', name])), expected, docker(['logs', name]))
}

function copy(name, source, destination) {
  docker(['cp', source, `${name}:${destination}`])
}

// Each distinct `<uid>:<gid> HOME=<home>` of the running LeapMux processes, one per line. The daemon can run more
// than one process of the binary. The owner of /proc/<pid> is the process's effective account. The command runs as
// the leapmux account, whatever IDs the container gave it: reading /proc/<pid>/exe of another account needs
// CAP_SYS_PTRACE, which Docker withholds even from root, so a daemon that runs as any other account reads as nothing.
function daemonAccounts(name) {
  return docker([
    'exec',
    '--user',
    'leapmux',
    name,
    'sh',
    '-c',
    'for p in /proc/[0-9]*; do if [ "$(readlink "$p/exe" 2>/dev/null)" = /usr/local/bin/leapmux ]; then '
    + 'printf "%s %s\\n" "$(stat -c %u:%g "$p")" "$(tr "\\0" "\\n" < "$p/environ" | grep "^HOME=")"; fi; done | sort -u',
  ])
}

// stopped stops a container as `docker stop` does, and asserts that its command exits with 0.
function stopped(name) {
  docker(['stop', '--time', '10', name])
  exited(name, 0)
}

// waitFor polls probe until it returns a value other than undefined, and returns that value. It fails when the
// container exits first, or when the deadline passes. An exception of probe counts as not ready yet.
async function waitFor(name, label, probe) {
  const deadline = Date.now() + deadlineMs
  let lastError
  while (Date.now() < deadline) {
    if (docker([
      'inspect',
      '--format',
      '{{.State.Running}}',
      name,
    ]) !== 'true') {
      throw new Error(`${label} exited before readiness:\n${docker(['logs', name])}`)
    }
    try {
      const value = await probe()
      if (value !== undefined)
        return value
    }
    catch (error) {
      lastError = error
    }
    // Docker startup is external state. Poll readiness, never assume a startup duration.
    await setTimeout(100)
  }
  throw new Error(`${label} did not become ready: ${lastError?.message}\n${docker(['logs', name])}`)
}

async function ready(name, setupRequired = true) {
  const address = docker(['port', name, '4327/tcp'])
  const url = `http://${address}/leapmux.v1.SystemService/GetSystemInfo`
  await waitFor(name, 'Hub', async () => {
    const response = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}',
      signal: AbortSignal.timeout(2000),
    })
    assert.equal(response.status, 200)
    assert.equal((await response.json()).setupRequired === true, setupRequired)
    return true
  })
}

async function readyWorker(name) {
  return await waitFor(name, 'Worker', () => {
    // With --json, `leapmux daemon worker status` prints the report as {"data": ...}.
    const status = JSON.parse(docker([
      'exec',
      name,
      'leapmux',
      'daemon',
      'worker',
      'status',
      '--json',
    ])).data
    if (status.readiness === 'ready' && status.registration.state === 'registered' && status.connection.state === 'connected')
      return status.registration.worker_id
    return undefined
  })
}

async function request(hubUrl, method, body, cookie = '') {
  const response = await fetch(`${hubUrl}/leapmux.v1.${method}`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      ...(cookie
        ? { Cookie: cookie }
        : {}),
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(deadlineMs),
  })
  assert.equal(response.status, 200, `${method}: ${response.status}`)
  return response
}

try {
  console.log(`Testing ${image}. Diagnostics: ${directory}`)
  const hub = create([
    '-e',
    'LEAPMUX_MODE=hub',
    '-p',
    '127.0.0.1::4327',
  ])
  docker(['start', hub])
  await ready(hub)
  assert.equal(daemonAccounts(hub), '1000:1000 HOME=/home/leapmux')
  assert.equal(docker([
    'exec',
    hub,
    'stat',
    '-c',
    '%u:%g %a',
    `${dataRoot}/hub/encryption.key`,
  ]), '1000:1000 600')
  // The daemon reads its default config file by itself, so the container creates none.
  assert.equal(docker([
    'exec',
    hub,
    'sh',
    '-c',
    `test ! -e ${configRoot}/hub && echo absent`,
  ]), 'absent')
  const key = docker([
    'exec',
    hub,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ])
  stopped(hub)
  docker(['start', hub])
  await ready(hub)
  assert.equal(docker([
    'exec',
    hub,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ]), key)
  stopped(hub)
  console.log('PASS: Hub startup, graceful stop, restart, and persistent encryption key')

  // One volume at the home directory holds LeapMux's files, so a container that replaces the first on that volume
  // keeps the Hub's encryption key.
  const homeOnlyVolume = `leapmux-home-only-test-${randomUUID()}`
  docker(['volume', 'create', homeOnlyVolume])
  volumes.push(homeOnlyVolume)
  const homeOnlyOptions = [
    '-e',
    'LEAPMUX_MODE=hub',
    '-p',
    '127.0.0.1::4327',
    '--volume',
    `${homeOnlyVolume}:/home/leapmux`,
  ]
  const homeOnly = create(homeOnlyOptions)
  docker(['start', homeOnly])
  await ready(homeOnly)
  const homeOnlyKey = docker([
    'exec',
    homeOnly,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ])
  stopped(homeOnly)
  const replacement = create(homeOnlyOptions)
  docker(['start', replacement])
  await ready(replacement)
  assert.equal(docker([
    'exec',
    replacement,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ]), homeOnlyKey)
  stopped(replacement)
  console.log('PASS: a volume at the home directory alone keeps the Hub across a replacement container')

  // A command other than the startup script finds the installation identity of the container too, because developer
  // tools creates it at its first read.
  const setupStatus = create([], ['leapmux', 'setup', 'status', '--json'])
  docker(['start', setupStatus])
  exited(setupStatus, 0)
  const statusLine = docker(['logs', setupStatus]).split('\n').find(line => line.startsWith('{'))
  assert(statusLine, 'setup status printed no JSON')
  const { data: setupData } = JSON.parse(statusLine)
  assert.equal(setupData.destinations.length, 1)
  assert.equal(typeof setupData.destinations[0].status.status.destination_id, 'string')
  console.log('PASS: a one-shot command gets the installation identity of the container')

  // Bootstrap only while the Hub is stopped, through the supported recovery CLI. A command after the image name
  // runs through the account switch, and the CLI finds the Hub's default data directory.
  const password = `Container-${randomUUID()}`
  const bootstrap = create(['-i', '--volumes-from', hub], [
    'leapmux',
    'recover',
    'create-admin',
    'container-admin',
    '--password-stdin',
  ])
  docker(['start', '-ai', bootstrap], deadlineMs, password)
  exited(bootstrap, 0)
  docker(['start', hub])
  await ready(hub, false)
  const hubUrl = `http://${docker(['port', hub, '4327/tcp'])}`
  const login = await request(hubUrl, 'AuthService/Login', { username: 'container-admin', password })
  const cookie = login.headers.getSetCookie().map(value => value.split(';')[0]).join('; ')
  assert(cookie, 'Login did not return a session cookie')
  const { sessionReport } = await login.json()
  const keyResponse = await request(hubUrl, 'WorkerManagementService/CreateRegistrationKey', {}, cookie)
  const { registrationKey } = await keyResponse.json()
  assert.equal(typeof registrationKey, 'string')
  assert(registrationKey.length > 0)
  const volume = `leapmux-worker-test-${randomUUID()}`
  docker(['volume', 'create', volume])
  volumes.push(volume)
  const stateVolume = `leapmux-state-test-${randomUUID()}`
  docker(['volume', 'create', stateVolume])
  volumes.push(stateVolume)
  const workerOptions = [
    '--network',
    `container:${hub}`,
    '--volume',
    `${volume}:${dataRoot}`,
    '--volume',
    `${stateVolume}:${stateRoot}`,
  ]
  const registration = create(['-i', ...workerOptions], [
    'leapmux',
    'daemon',
    'worker',
    'register',
    '--hub',
    'http://127.0.0.1:4327',
    '--registration-key-stdin',
    '--timeout',
    '30s',
  ])
  docker(['start', '-ai', registration], deadlineMs, registrationKey)
  exited(registration, 0)
  const credentials = create([
    '--volume',
    `${volume}:${dataRoot}`,
    '--volume',
    `${stateVolume}:${stateRoot}`,
    '--entrypoint',
    '/bin/sh',
  ], [
    '-c',
    `test -f ${dataRoot}/worker/credentials.json && test -f ${dataRoot}/worker/worker.db && test ! -e ${dataRoot}/worker/lifecycle/runtime.yaml && test ! -e ${stateRoot}/worker/pending-registration.json`,
  ])
  docker(['start', credentials])
  exited(credentials, 0)
  const emptyMachineID = join(directory, 'empty-machine-id')
  writeFileSync(emptyMachineID, '')
  const persistedWorkerOptions = [
    ...workerOptions,
    '-e',
    'LEAPMUX_MODE=worker',
    '-v',
    `${emptyMachineID}:/etc/machine-id:ro`,
    '-v',
    `${emptyMachineID}:/var/lib/dbus/machine-id:ro`,
  ]
  const worker = create(persistedWorkerOptions)
  docker(['start', worker])
  const workerId = await readyWorker(worker)
  assert.equal(typeof workerId, 'string')
  assert(workerId.length > 0)
  const setupDestination = (name) => {
    const { data } = JSON.parse(docker([
      'exec',
      name,
      'leapmux',
      'setup',
      'status',
      '--json',
    ]))
    assert.equal(data.destinations.length, 1)
    // Each destination reports the GetDevtoolsResponse, which holds the DevtoolsStatus.
    const { destination_id: id } = data.destinations[0].status.status
    assert.equal(typeof id, 'string')
    assert(id.length > 0)
    return id
  }
  const destination = setupDestination(worker)
  if (process.env.LEAPMUX_TEST_WORKER_LIFECYCLE === '1') {
    const evidence = () => {
      const identity = docker([
        'inspect',
        '--format',
        '{{.Id}} {{.State.Pid}} {{.RestartCount}}',
        worker,
      ])
      const processes = docker([
        'top',
        worker,
        '-eo',
        'pid,ppid,uid,args',
      ]).split('\n').slice(1).map(line => line.trim().split(/\s+/))
      const children = processes.filter(fields => fields.includes('--worker-child'))
      assert.equal(children.length, 1)
      const [pid, parent, uid] = children[0]
      const supervisor = processes.find(fields => fields[0] === parent)
      assert(supervisor && supervisor.includes('worker') && supervisor.includes('run'))
      assert(Number(uid) > 0 && uid === supervisor[2])
      const { data } = JSON.parse(docker([
        'exec',
        '--user',
        'leapmux',
        '-e',
        'HOME=/home/leapmux',
        worker,
        'leapmux',
        'daemon',
        'worker',
        'status',
        '--json',
      ]))
      assert.equal(data.registration.worker_id, workerId)
      assert(data.process.pid && data.attempt.id)
      return {
        identity,
        parent,
        uid,
        pid,
        child: data.process.pid,
        attempt: data.attempt.id,
      }
    }
    const before = evidence()
    const browser = spawnSync('bun', [
      join(root, 'frontend/scripts/test-container-worker.ts'),
    ], {
      input: JSON.stringify({
        hubUrl,
        workerId,
        adminUserId: sessionReport?.user?.id,
        username: 'container-admin',
        password,
      }),
      timeout: 300000,
      stdio: ['pipe', 'inherit', 'inherit'],
    })
    assert.ifError(browser.error)
    assert.equal(browser.status, 0)
    const after = evidence()
    for (const key of ['identity', 'parent', 'uid'])
      assert.equal(after[key], before[key])
    for (const key of ['pid', 'child', 'attempt'])
      assert.notEqual(after[key], before[key])
  }
  stopped(worker)
  const recreated = create(persistedWorkerOptions)
  docker(['start', recreated])
  assert.equal(await readyWorker(recreated), workerId)
  assert.equal(setupDestination(recreated), destination)
  stopped(recreated)
  stopped(hub)
  console.log('PASS: one-shot Worker registration exits, a replacement container preserves its Worker registration and setup destination')

  // A container that starts as root gives the leapmux account the requested IDs and its directories, and runs each
  // command as that account: a one-shot command and the daemon. GID 20 also belongs to dialout in both images, as it
  // does to staff on a macOS host.
  const switchOptions = [
    '--user',
    'root',
    '-e',
    'LEAPMUX_UID=1234',
    '-e',
    'LEAPMUX_GID=20',
  ]
  const switched = create([
    ...switchOptions,
    '-e',
    'LEAPMUX_MODE=hub',
    '-p',
    '127.0.0.1::4327',
  ])
  docker(['start', switched])
  await ready(switched)
  stopped(switched)
  const switchedBootstrap = create([
    '-i',
    '--volumes-from',
    switched,
    ...switchOptions,
  ], [
    'leapmux',
    'recover',
    'create-admin',
    'switched-admin',
    '--password-stdin',
  ])
  docker(['start', '-ai', switchedBootstrap], deadlineMs, password)
  exited(switchedBootstrap, 0)
  // A restart finds the account with these IDs already, and must start the same way.
  for (const attempt of ['start after the bootstrap', 'restart']) {
    docker(['start', switched])
    await ready(switched, false)
    assert.equal(daemonAccounts(switched), '1234:20 HOME=/home/leapmux', attempt)
    assert.equal(docker([
      'exec',
      switched,
      'find',
      '/home/leapmux',
      '(',
      '!',
      '-user',
      '1234',
      '-o',
      '!',
      '-group',
      '20',
      ')',
      '-print',
    ]), '', attempt)
    // `docker exec --user leapmux` resolves the account name in the container, so it reaches the changed IDs.
    assert.equal(docker([
      'exec',
      '--user',
      'leapmux',
      switched,
      'id',
      '-u',
    ]), '1234', attempt)
    stopped(switched)
  }
  console.log('PASS: a root start runs the one-shot command and the Hub as LEAPMUX_UID and LEAPMUX_GID')

  // A stand-in for the daemon that reports that the startup ran it.
  const unexpected = join(directory, 'unexpected')
  writeFileSync(unexpected, '#!/bin/sh\necho probe-ran\nexit 0\n', { mode: 0o755 })

  // LeapMux binds each data directory to the UID that created it, so a switch on the default account's volume fails
  // instead of moving its LeapMux data to the new UID. The switch refuses before it changes anything, so the home
  // directory, the data root, and each file in it keep their owner. A claim of the home directory would lock the
  // default account out of its own data in the Ubuntu variant, whose home directory has mode 0750.
  const foreign = create([
    '--volumes-from',
    hub,
    ...switchOptions,
    '-e',
    'LEAPMUX_MODE=hub',
  ])
  docker(['start', foreign])
  exited(foreign, 1)
  assert.match(docker(['logs', foreign]), /error: UID 1234 cannot write \/home\/leapmux\/\.local\/share\/leapmux\. UID 1000 owns it, and LeapMux binds its files to the UID that created them\. Start the container as root with LEAPMUX_UID=1000/)
  assert.equal(docker([
    'run',
    '--rm',
    '--volumes-from',
    hub,
    '--entrypoint',
    'stat',
    image,
    '-c',
    '%u:%g',
    '/home/leapmux',
    '/home/leapmux/.local/share',
    dataRoot,
    `${dataRoot}/hub/encryption.key`,
    `${dataRoot}/hub`,
  ]), Array.from({ length: 5 }).fill('1000:1000').join('\n'))
  console.log('PASS: a root start under another UID refuses the LeapMux data of the default account and leaves it alone')

  // A data root that root owns, such as a host directory of root, holds files that the account cannot use either, and
  // root keeps them by running without a switch. A new volume takes the owner of the image's data root, so the setup
  // gives the root to root.
  const rootData = `leapmux-root-data-test-${randomUUID()}`
  docker(['volume', 'create', rootData])
  volumes.push(rootData)
  docker([
    'run',
    '--rm',
    '--user',
    'root',
    '-v',
    `${rootData}:${dataRoot}`,
    '--entrypoint',
    'sh',
    image,
    '-c',
    'chown 0:0 "$1" && touch "$1/root-file"',
    'sh',
    dataRoot,
  ])
  const rootOwned = create([
    '-v',
    `${rootData}:${dataRoot}`,
    ...switchOptions,
    '-e',
    'LEAPMUX_MODE=hub',
  ])
  docker(['start', rootOwned])
  exited(rootOwned, 1)
  assert.match(docker(['logs', rootOwned]), /error: UID 1234 cannot write \/home\/leapmux\/\.local\/share\/leapmux\. UID 0 owns it, and LeapMux binds its files to the UID that created them\. Start the container as root without LEAPMUX_UID and LEAPMUX_GID, or give UID 1234 a new volume\./)
  console.log('PASS: a root start under another UID refuses LeapMux data that root created')

  // A command after the image name runs as the switched account, with its home directory.
  const command = create(switchOptions, ['sh', '-c', 'echo "account $(id -u):$(id -g) $HOME"'])
  docker(['start', command])
  exited(command, 0)
  assert.match(docker(['logs', command]), /^account 1234:20 \/home\/leapmux$/m)
  console.log('PASS: a command after the image name runs as LEAPMUX_UID and LEAPMUX_GID')

  // A volume inside the home directory keeps its owner, also when it shares the device of a home directory volume. The
  // command keeps each supplementary group that the container adds, such as the group of a mounted Docker socket, and
  // leaves the groups of root's account behind.
  const homeVolume = `leapmux-home-test-${randomUUID()}`
  const sourceVolume = `leapmux-source-test-${randomUUID()}`
  for (const name of [homeVolume, sourceVolume]) {
    docker(['volume', 'create', name])
    volumes.push(name)
  }
  docker([
    'run',
    '--rm',
    '--user',
    'root',
    '--volume',
    `${sourceVolume}:/source`,
    '--entrypoint',
    'chown',
    image,
    '4321:4321',
    '/source',
  ])
  // The home volume holds files that a derived image creates deep in the home directory, and LeapMux files of UID
  // 1000 in a data root that the new account owns. A data root that another UID owns would stop the switch.
  docker([
    'run',
    '--rm',
    '--user',
    'root',
    '--volume',
    `${homeVolume}:/home-volume`,
    '--entrypoint',
    '/bin/sh',
    image,
    '-c',
    'mkdir -p /home-volume/.local/bin /home-volume/.claude /home-volume/.local/share/leapmux/hub '
    + '&& : > /home-volume/.local/bin/agent && echo secret > /home-volume/.claude/settings.json '
    + '&& chmod 600 /home-volume/.claude/settings.json && : > /home-volume/.local/share/leapmux/hub/data '
    + '&& chown -R 1000:1000 /home-volume && chown 1234:20 /home-volume/.local/share/leapmux',
  ])
  const mounted = create([
    ...switchOptions,
    '--group-add',
    '999',
    '--volume',
    `${homeVolume}:/home/leapmux`,
    '--volume',
    `${sourceVolume}:/home/leapmux/src`,
  ], [
    'sh',
    '-c',
    'echo "source $(stat -c %u:%g /home/leapmux/src)"; echo "groups $(id -G)"; '
    + 'echo "settings $(cat /home/leapmux/.claude/settings.json)"; '
    + 'echo "foreign $(find /home/leapmux -path /home/leapmux/src -prune -o ! -user 1234 -print | sort | tr "\\n" " ")"',
  ])
  docker(['start', mounted])
  exited(mounted, 0)
  const mountedLogs = docker(['logs', mounted])
  assert.match(mountedLogs, /^source 4321:4321$/m)
  assert.match(mountedLogs, /^settings secret$/m)
  // Only the LeapMux files of UID 1000 keep their owner, because the claim never enters the data root.
  assert.equal(mountedLogs.match(/^foreign (.*)$/m)?.[1].trim(), `${dataRoot}/hub ${dataRoot}/hub/data`)
  assert.deepEqual(mountedLogs.match(/^groups (.*)$/m)?.[1].split(' ').sort(), ['20', '999'])
  console.log('PASS: a switch claims the home directory, leaves its mounts and the LeapMux files of another UID alone, and keeps the groups that the container adds')

  // A switch leaves a root that holds files to its owner, so the root can be read-only, as a Kubernetes ConfigMap is.
  const configVolume = `leapmux-config-test-${randomUUID()}`
  docker(['volume', 'create', configVolume])
  volumes.push(configVolume)
  docker([
    'run',
    '--rm',
    '--user',
    'root',
    '--volume',
    `${configVolume}:/config`,
    '--entrypoint',
    '/bin/sh',
    image,
    '-c',
    'mkdir /config/hub && : > /config/hub/hub.yaml && chmod 644 /config/hub/hub.yaml',
  ])
  const readOnlyConfig = create([
    ...switchOptions,
    '-e',
    'LEAPMUX_MODE=hub',
    '-e',
    'LEAPMUX_BIN=/probe',
    '--volume',
    `${configVolume}:${configRoot}:ro`,
  ])
  copy(readOnlyConfig, unexpected, '/probe')
  docker(['start', readOnlyConfig])
  exited(readOnlyConfig, 0)
  assert.match(docker(['logs', readOnlyConfig]), /probe-ran/)
  console.log('PASS: a switch starts with a read-only configuration root')

  // A runtime that ignores the volumes of an image, as Podman does with --image-volume=ignore, leaves the roots
  // missing in a home directory that one volume holds. The switch leaves them for leapmux-start to create as the
  // account. The command runs the switch without s6, in a home directory without the roots.
  const missingRoots = create([
    '--user',
    'root',
    '--entrypoint',
    '/bin/sh',
  ], [
    '-c',
    'sed -i "s#:/home/leapmux:#:/tmp/home:#" /etc/passwd && mkdir /tmp/home '
    + '&& LEAPMUX_UID=1234 sh /usr/local/bin/leapmux-switch sh -c \'echo "switched $(id -u) $HOME $(stat -c %u /tmp/home)"\'',
  ])
  docker(['start', missingRoots])
  exited(missingRoots, 0)
  assert.match(docker(['logs', missingRoots]), /^switched 1234 \/tmp\/home 1234$/m)
  console.log('PASS: a switch leaves a missing root for the startup to create')

  // The command receives the signal of `docker stop` and finishes its shutdown, even past the 3 seconds that s6 waits
  // by itself, and the container exits with the status of the command.
  const graceful = create([], ['sh', '-c', 'trap "sleep 5; echo stopped-gracefully; exit 7" TERM; echo started; while :; do sleep 1; done'], { keepGraceTime: true })
  docker(['start', graceful])
  await waitFor(graceful, 'command', () => /^started$/m.test(docker(['logs', graceful])) || undefined)
  docker(['stop', '--time', '30', graceful])
  exited(graceful, 7)
  assert.match(docker(['logs', graceful]), /^stopped-gracefully$/m)
  console.log('PASS: docker stop lets the command finish its shutdown and keeps its exit status')

  // The probe checks the startup script's arguments, environment, account, and filesystem effects.
  // Its exit status also verifies that s6 propagates the primary process's result.
  const probe = join(directory, 'probe')
  writeFileSync(probe, `#!/bin/sh
set -eu
test "$#" -eq 3
test "$1" = daemon
test "$2" = "$LEAPMUX_MODE"
test "$3" = run
test "$LEAPMUX_HUB_LOG_LEVEL" = debug
test "$(id -u):$(id -g)" = "$PROBE_ACCOUNT"
test "$HOME" = "$PROBE_HOME"
test "$(stat -c %u:%g "\${HOME%/}/.local/share/leapmux")" = "$PROBE_ACCOUNT"
test "$(stat -c %u:%g "\${HOME%/}/.local/state/leapmux")" = "$PROBE_ACCOUNT"
# A switch leaves each mount inside the home directory to its owner, read-only or not.
if test "$PROBE_MOUNTS" = yes; then
  test "$(stat -c %u:%g /home/leapmux/mounted /home/leapmux/scratch)" = "0:0
0:0"
fi
echo probe-ran
if test "$PROBE_EXIT" = signal; then kill -KILL $$; fi
exit "$PROBE_EXIT"
`, { mode: 0o755 })

  for (const { label, mode, result, mounts = false, options = [], account, home, warning } of [
    {
      // With --cap-drop ALL, the setuid helper of s6 needs no-new-privileges to start.
      label: 'the default account under no-new-privileges and without capabilities',
      mode: 'hub',
      result: '0',
      options: [
        '--security-opt',
        'no-new-privileges',
        '--cap-drop',
        'ALL',
      ],
      account: '1000:1000',
      home: '/home/leapmux',
    },
    {
      // The command runs with the home directory of its account, where developer tools finds its files.
      label: 'an operator HOME',
      mode: 'worker',
      result: '0',
      options: ['-e', 'HOME=/tmp/relocated'],
      account: '1000:1000',
      home: '/home/leapmux',
    },
    {
      label: 'a root start that switches with mounts in the home directory',
      mode: 'worker',
      result: '23',
      mounts: true,
      options: [
        '--user',
        'root',
        '-e',
        'LEAPMUX_UID=1234',
        '-e',
        'LEAPMUX_GID=1234',
        '--tmpfs',
        '/home/leapmux/mounted:ro',
        '--tmpfs',
        '/home/leapmux/scratch',
      ],
      account: '1234:1234',
      home: '/home/leapmux',
    },
    {
      label: 'a root start that switches to a shared GID',
      mode: 'dev',
      result: '0',
      options: switchOptions,
      account: '1234:20',
      home: '/home/leapmux',
    },
    {
      label: 'a root start without a switch',
      mode: 'solo',
      result: 'signal',
      options: ['--user', 'root'],
      account: '0:0',
      home: '/root',
      warning: /^warning: LeapMux runs as root/m,
    },
    {
      // A Hub runs no agent or terminal, so it does not warn about root.
      label: 'a root start of a Hub without a switch',
      mode: 'hub',
      result: '0',
      options: ['--user', 'root'],
      account: '0:0',
      home: '/root',
    },
    {
      // Docker gives a UID without an account the home directory /.
      label: 'a UID without an account',
      mode: 'worker',
      result: '0',
      options: [
        '--user',
        '4321:4321',
        '--tmpfs',
        '/.local:uid=4321,gid=4321',
      ],
      account: '4321:4321',
      home: '/',
      warning: /^warning: UID 4321 has no account in this container/m,
    },
  ]) {
    const name = create([
      ...options,
      '-e',
      `LEAPMUX_MODE=${mode}`,
      '-e',
      'LEAPMUX_BIN=/probe',
      '-e',
      'LEAPMUX_HUB_LOG_LEVEL=debug',
      '-e',
      `PROBE_EXIT=${result}`,
      '-e',
      `PROBE_ACCOUNT=${account}`,
      '-e',
      `PROBE_HOME=${home}`,
      '-e',
      `PROBE_MOUNTS=${mounts ? 'yes' : 'no'}`,
    ])
    copy(name, probe, '/probe')
    docker(['start', name])
    exited(name, result === 'signal'
      ? 137
      : Number(result))
    const logs = docker(['logs', name])
    assert.match(logs, /probe-ran/)
    if (warning)
      assert.match(logs, warning)
    else
      assert.doesNotMatch(logs, /^warning:/m)
    console.log(`PASS: ${mode} arguments, environment, configuration, and exit ${result} for ${label}`)
  }

  // A case without a stand-in stops before it runs a command, and docker cp cannot write a read-only container.
  for (const { label, options = [], standIn = true, message } of [
    {
      label: 'an ID change without a root start',
      options: ['-e', 'LEAPMUX_UID=1234'],
      message: /LEAPMUX_UID and LEAPMUX_GID can change the IDs only when the container starts as root\. This container runs as UID 1000 and GID 1000\./,
    },
    {
      label: 'a UID of another account',
      options: [
        '--user',
        'root',
        '-e',
        'LEAPMUX_UID=65534',
      ],
      message: /LEAPMUX_UID 65534 already belongs to the account nobody in this image/,
    },
    {
      label: 'a UID that is not a number',
      options: [
        '--user',
        'root',
        '-e',
        'LEAPMUX_UID=leapmux',
      ],
      message: /LEAPMUX_UID must be a decimal number from 1 to 4294967294: leapmux/,
    },
    {
      label: 'a switch on a read-only root file system',
      options: [
        '--read-only',
        '--tmpfs',
        '/run:exec',
        '--user',
        'root',
        '-e',
        'LEAPMUX_UID=1234',
      ],
      standIn: false,
      message: /LEAPMUX_UID and LEAPMUX_GID need a writable \/etc, where the startup gives the leapmux account its IDs\./,
    },
    {
      label: 'a UID that cannot write its home directory',
      options: ['--user', '4321:4321'],
      message: /UID 4321 cannot write \/\.local\/share\/leapmux\. Its home directory is \/, as Docker sets it for a UID without an account in this container\./,
    },
    {
      // Root can write a directory whatever its mode, but not a read-only file system.
      label: 'a data root that root cannot create',
      options: [
        '--read-only',
        '--tmpfs',
        '/run:exec',
        '--user',
        'root',
      ],
      standIn: false,
      message: /error: UID 0 cannot write \/root\/\.local\/share\/leapmux\./,
    },
    {
      // A mounted directory exists already, so the startup checks that the account can write it.
      label: 'a data root that the account cannot write',
      options: ['--tmpfs', `${dataRoot}:ro`],
      message: /error: UID 1000 cannot write \/home\/leapmux\/\.local\/share\/leapmux\. Make UID 1000 the owner of it and of each directory in it/,
    },
  ]) {
    const name = create([
      ...options,
      '-e',
      'LEAPMUX_MODE=hub',
      '-e',
      'LEAPMUX_BIN=/probe',
    ])
    if (standIn)
      copy(name, unexpected, '/probe')
    docker(['start', name])
    exited(name, 1)
    const logs = docker(['logs', name])
    assert.doesNotMatch(logs, /probe-ran/)
    assert.match(logs, message)
    console.log(`PASS: rejected ${label}`)
  }

  for (const mode of [null, '', 'invalid']) {
    const name = create(mode === null
      ? []
      : ['-e', `LEAPMUX_MODE=${mode}`])
    docker(['start', name])
    exited(name, 1)
    assert.match(docker(['logs', name]), /LEAPMUX_MODE must be one of/)
    console.log(`PASS: rejected mode ${JSON.stringify(mode)}`)
  }

  const missingBinary = create([
    '-e',
    'LEAPMUX_MODE=hub',
    '-e',
    'LEAPMUX_BIN=/missing-leapmux-binary',
  ])
  docker(['start', missingBinary])
  exited(missingBinary, 127)
  console.log('PASS: missing executable returns exit 127')

  const override = create([], ['/bin/sh', '-c', 'exit 19'])
  docker(['start', override])
  exited(override, 19)
  console.log('PASS: explicit Docker command exits with its own status')
}
catch (error) {
  failures.push(error)
}
finally {
  for (const name of containers) {
    try {
      writeFileSync(join(directory, `${name}.log`), docker(['logs', name]))
    }
    catch (error) {
      failures.push(error)
    }
    try {
      docker(['rm', '--force', '--volumes', name])
    }
    catch (error) {
      failures.push(error)
    }
  }
  for (const volume of volumes) {
    try {
      docker(['volume', 'rm', volume])
    }
    catch (error) {
      failures.push(error)
    }
  }
}
if (failures.length > 0)
  throw new AggregateError(failures, `Image tests failed. Diagnostics: ${directory}`)
