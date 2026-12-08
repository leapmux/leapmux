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
// The default roots of the leapmux account's files, which the image declares as volumes.
const configRoot = '/home/leapmux/.config/leapmux'
const dataRoot = '/home/leapmux/.local/share/leapmux'

function docker(args, timeout = deadlineMs) {
  const result = spawnSync('docker', args, { encoding: 'utf8', timeout, maxBuffer: 8 * 1024 * 1024 })
  if (result.error || result.status !== 0)
    throw new Error(`docker ${args[0]} failed: ${result.error?.message ?? result.stderr}`)
  return (args[0] === 'logs'
    ? result.stdout + result.stderr
    : result.stdout).trim()
}

function create(options = [], command = []) {
  const name = `leapmux-test-${randomUUID()}`
  docker([
    'create',
    '--name',
    name,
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

async function ready(name, setupRequired = true) {
  const address = docker(['port', name, '4327/tcp'])
  const url = `http://${address}/leapmux.v1.SystemService/GetSystemInfo`
  const deadline = Date.now() + deadlineMs
  let lastError
  while (Date.now() < deadline) {
    if (docker([
      'inspect',
      '--format',
      '{{.State.Running}}',
      name,
    ]) !== 'true') {
      throw new Error(`Hub exited before readiness:\n${docker(['logs', name])}`)
    }
    try {
      const response = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}',
        signal: AbortSignal.timeout(2000),
      })
      assert.equal(response.status, 200)
      assert.equal((await response.json()).setupRequired === true, setupRequired)
      return
    }
    catch (error) {
      lastError = error
    }
    // Docker startup is external state. Poll readiness, never assume a startup duration.
    await setTimeout(100)
  }
  throw new Error(`Hub did not become ready: ${lastError?.message}\n${docker(['logs', name])}`)
}

async function readyWorker(name) {
  const deadline = Date.now() + deadlineMs
  let lastError
  while (Date.now() < deadline) {
    if (docker([
      'inspect',
      '--format',
      '{{.State.Running}}',
      name,
    ]) !== 'true') {
      throw new Error(`Worker exited before readiness:\n${docker(['logs', name])}`)
    }
    try {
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
    }
    catch (error) {
      lastError = error
    }
    // The container starts independently of the test's readiness waiter.
    await setTimeout(100)
  }
  throw new Error(`Worker did not become ready: ${lastError?.message}\n${docker(['logs', name])}`)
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
    `${configRoot}/hub/hub.yaml`,
  ]), '1000:1000 600\n1000:1000 600')
  const key = docker([
    'exec',
    hub,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ])
  docker(['stop', '--time', '10', hub])
  exited(hub, 0)
  docker(['start', hub])
  await ready(hub)
  assert.equal(docker([
    'exec',
    hub,
    'sha256sum',
    `${dataRoot}/hub/encryption.key`,
  ]), key)
  docker(['stop', '--time', '10', hub])
  exited(hub, 0)
  console.log('PASS: Hub startup, graceful stop, restart, and persistent encryption key')

  // Bootstrap only while the Hub is stopped, through the supported recovery CLI. A command after the image name
  // runs through the account switch, and the CLI finds the Hub's default data directory.
  const password = `Container-${randomUUID()}`
  const bootstrap = create(['--volumes-from', hub], [
    'leapmux',
    'recover',
    'create-admin',
    'container-admin',
    '--password',
    password,
  ])
  docker(['start', bootstrap])
  exited(bootstrap, 0)
  docker(['start', hub])
  await ready(hub, false)
  const hubUrl = `http://${docker(['port', hub, '4327/tcp'])}`
  const login = await request(hubUrl, 'AuthService/Login', { username: 'container-admin', password })
  const cookie = login.headers.getSetCookie().map(value => value.split(';')[0]).join('; ')
  assert(cookie, 'Login did not return a session cookie')
  await login.arrayBuffer()
  const keyResponse = await request(hubUrl, 'WorkerManagementService/CreateRegistrationKey', {}, cookie)
  const { registrationKey } = await keyResponse.json()
  assert.equal(typeof registrationKey, 'string')
  assert(registrationKey.length > 0)
  const volume = `leapmux-worker-test-${randomUUID()}`
  docker(['volume', 'create', volume])
  volumes.push(volume)
  const workerOptions = [
    '--network',
    `container:${hub}`,
    '--volume',
    `${volume}:${dataRoot}`,
  ]
  const registration = create(workerOptions, [
    'leapmux',
    'daemon',
    'worker',
    'register',
    '--hub',
    'http://127.0.0.1:4327',
    '--registration-key',
    registrationKey,
    '--timeout',
    '30s',
  ])
  docker(['start', registration])
  exited(registration, 0)
  const credentials = create([
    '--volume',
    `${volume}:${dataRoot}`,
    '--entrypoint',
    '/bin/sh',
  ], [
    '-c',
    `test -f ${dataRoot}/worker/state.json && test ! -e ${dataRoot}/worker/worker.db && test ! -e ${dataRoot}/worker/pending-registration.json`,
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
    // Each destination reports the GetDeveloperToolsResponse, which holds the DeveloperToolsStatus.
    const { destination_id: id } = data.destinations[0].status.status
    assert.equal(typeof id, 'string')
    assert(id.length > 0)
    return id
  }
  const destination = setupDestination(worker)
  docker(['stop', '--time', '10', worker])
  exited(worker, 0)
  const recreated = create(persistedWorkerOptions)
  docker(['start', recreated])
  assert.equal(await readyWorker(recreated), workerId)
  assert.equal(setupDestination(recreated), destination)
  docker(['stop', '--time', '10', recreated])
  exited(recreated, 0)
  docker(['stop', '--time', '10', hub])
  exited(hub, 0)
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
  docker(['stop', '--time', '10', switched])
  exited(switched, 0)
  const switchedBootstrap = create(['--volumes-from', switched, ...switchOptions], [
    'leapmux',
    'recover',
    'create-admin',
    'switched-admin',
    '--password',
    password,
  ])
  docker(['start', switchedBootstrap])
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
    docker(['stop', '--time', '10', switched])
    exited(switched, 0)
  }
  console.log('PASS: a root start runs the one-shot command and the Hub as LEAPMUX_UID and LEAPMUX_GID')

  // LeapMux binds each data directory to the UID that created it, so a switch on the default account's volumes fails
  // instead of moving their data to the new UID.
  const foreign = create([
    '--volumes-from',
    hub,
    ...switchOptions,
    '-e',
    'LEAPMUX_MODE=hub',
  ])
  docker(['start', foreign])
  assert.notEqual(Number(docker(['wait', foreign])), 0)
  assert.match(docker(['logs', foreign]), /permission denied|belongs to account "1000"/i)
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
    `${dataRoot}/hub/encryption.key`,
    `${dataRoot}/hub`,
    `${configRoot}/hub/hub.yaml`,
  ]), '1000:1000\n1000:1000\n1000:1000')
  console.log('PASS: a root start under another UID refuses the volumes of the default account and leaves their data alone')

  // A command after the image name runs as the switched account, with its home directory.
  const command = create(switchOptions, ['sh', '-c', 'echo "account $(id -u):$(id -g) $HOME"'])
  docker(['start', command])
  exited(command, 0)
  assert.match(docker(['logs', command]), /^account 1234:20 \/home\/leapmux$/m)
  console.log('PASS: a command after the image name runs as LEAPMUX_UID and LEAPMUX_GID')

  // The probe checks the startup script's arguments, environment, account, and filesystem effects.
  // Its exit status also verifies that s6 propagates the primary process's result.
  const probe = join(directory, 'probe')
  writeFileSync(probe, `#!/bin/sh
set -eu
test "$#" -eq 5
test "$1" = daemon
test "$2" = "$LEAPMUX_MODE"
test "$3" = run
test "$4" = --config
test "$5" = "\${HOME%/}/.config/leapmux/$LEAPMUX_MODE/$LEAPMUX_MODE.yaml"
test "$LEAPMUX_HUB_LOG_LEVEL" = debug
test "$(id -u):$(id -g)" = "$PROBE_ACCOUNT"
test "$HOME" = "$PROBE_HOME"
test -f "$5"
test "$(stat -c '%u:%g %a' "$5")" = "$PROBE_ACCOUNT 600"
if test "$PROBE_EXISTING" = yes; then
  test "$(cat "$5")" = preserved
else
  test ! -s "$5"
fi
identity="\${HOME%/}/.local/share/leapmux/.setup-installation-id"
test "$(stat -c '%u:%g %a' "$identity")" = "$PROBE_ACCOUNT 600"
# A switch leaves each mount inside the home directory to its owner, read-only or not.
if test "$PROBE_MOUNTS" = yes; then
  test "$(stat -c %u:%g /home/leapmux/mounted /home/leapmux/scratch)" = "0:0
0:0"
fi
echo probe-ran
if test "$PROBE_EXIT" = signal; then kill -KILL $$; fi
exit "$PROBE_EXIT"
`, { mode: 0o755 })

  for (const { label, mode, result, existing = false, mounts = false, options = [], account, home, warning } of [
    {
      label: 'the default account under no-new-privileges, with an existing configuration',
      mode: 'hub',
      result: '0',
      existing: true,
      options: ['--security-opt', 'no-new-privileges'],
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
      // Docker gives a UID without an account the home directory /.
      label: 'a UID without an account',
      mode: 'worker',
      result: '0',
      options: [
        '--user',
        '4321:4321',
        '--tmpfs',
        '/.config:uid=4321,gid=4321',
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
      `PROBE_EXISTING=${existing ? 'yes' : 'no'}`,
      '-e',
      `PROBE_ACCOUNT=${account}`,
      '-e',
      `PROBE_HOME=${home}`,
      '-e',
      `PROBE_MOUNTS=${mounts ? 'yes' : 'no'}`,
    ])
    copy(name, probe, '/probe')
    if (existing) {
      // The account itself writes the configuration into the volume, as an operator who edits it does.
      docker([
        'run',
        '--rm',
        '--volumes-from',
        name,
        '--entrypoint',
        '/bin/sh',
        image,
        '-c',
        `mkdir -p ${configRoot}/${mode} && (umask 077 && printf preserved > ${configRoot}/${mode}/${mode}.yaml)`,
      ])
    }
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

  const unexpected = join(directory, 'unexpected')
  writeFileSync(unexpected, '#!/bin/sh\necho probe-ran\nexit 0\n', { mode: 0o755 })
  for (const { label, options, message } of [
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
      label: 'a UID that cannot write its home directory',
      options: ['--user', '4321:4321'],
      message: /UID 4321 cannot write \/\.config\/leapmux\/hub\. Make UID 4321 the owner of \/\.config\/leapmux and everything in it/,
    },
  ]) {
    const name = create([
      ...options,
      '-e',
      'LEAPMUX_MODE=hub',
      '-e',
      'LEAPMUX_BIN=/probe',
    ])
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

  // /proc cannot hold an application directory, even when the container runs as root.
  const badDirectory = create([
    '--user',
    'root',
    '-e',
    'HOME=/proc/leapmux-test',
    '-e',
    'LEAPMUX_MODE=hub',
    '-e',
    'LEAPMUX_BIN=/probe',
  ])
  copy(badDirectory, unexpected, '/probe')
  docker(['start', badDirectory])
  assert.notEqual(Number(docker(['wait', badDirectory])), 0)
  assert.doesNotMatch(docker(['logs', badDirectory]), /probe-ran/)
  console.log('PASS: directory creation failure stops startup')

  const configFailure = create([
    '-e',
    'LEAPMUX_MODE=hub',
    '-e',
    'LEAPMUX_BIN=/probe',
  ])
  const blocked = join(directory, 'blocked', 'hub', 'hub.yaml')
  mkdirSync(blocked, { recursive: true })
  copy(configFailure, join(directory, 'blocked', 'hub'), `${configRoot}/hub`)
  copy(configFailure, unexpected, '/probe')
  docker(['start', configFailure])
  assert.notEqual(Number(docker(['wait', configFailure])), 0)
  assert.doesNotMatch(docker(['logs', configFailure]), /probe-ran/)
  console.log('PASS: invalid configuration path stops startup')

  const readOnly = create([
    '-e',
    'LEAPMUX_MODE=hub',
    '-e',
    'LEAPMUX_BIN=/probe',
    '--tmpfs',
    `${configRoot}/hub:ro`,
  ])
  copy(readOnly, unexpected, '/probe')
  docker(['start', readOnly])
  assert.notEqual(Number(docker(['wait', readOnly])), 0)
  const readOnlyLogs = docker(['logs', readOnly])
  assert.doesNotMatch(readOnlyLogs, /probe-ran/)
  assert.match(readOnlyLogs, /[Rr]ead-only file system/)
  assert.match(readOnlyLogs, /UID 1000 cannot write \/home\/leapmux\/\.config\/leapmux\/hub\/hub\.yaml\./)
  console.log('PASS: configuration creation failure stops startup')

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
