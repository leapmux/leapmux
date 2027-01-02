import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_NAMES } from './go-tools.mjs'

const root = resolve(import.meta.dirname, '..')
const readYaml = path => Bun.YAML.parse(readFileSync(resolve(root, path), 'utf8'))
const expression = body => `\${{ ${body} }}`
// Each native runner tests the resource monitor's probes for its own OS.
const MONITOR_TEST = 'node scripts/run-bun-tests.mjs ci-monitor --timeout 30000 scripts/ci-resource-monitor.test.mjs scripts/ci-resource-monitor/'
const TAR_READER_BUILD = 'GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" go build -o .tmp/leapmux-test-tar-reader{{if eq OS "windows"}}.exe{{end}} ./scripts/test-support/tar-reader.go'
const CI_RESULTS_TEST = 'node scripts/run-bun-tests.mjs ci-results --timeout 30000 ./scripts/run-test-suite.test.mjs ./scripts/archive-test-results.test.mjs ./scripts/run-bun-tests.test.mjs ./scripts/test-results-path.test.mjs ./scripts/test-results-tar.test.mjs ./scripts/test-support/tar-reader.test.mjs'
const CACHE_NATIVE_TEST = 'node scripts/run-bun-tests.mjs cache-native --timeout 120000 ./scripts/cache-policy.test.mjs ./scripts/cache-snapshot.test.mjs ./scripts/cache-snapshot.native.test.mjs ./scripts/test-support.test.mjs ./scripts/run-go-tool.test.mjs ./scripts/download-go-modules.test.mjs ./scripts/download-cli-tools.test.mjs'
// The two Rust workspaces: the desktop shell and the Computer Use companion.
const RUST_WORKSPACES = ['desktop/rust', 'computer/rust']
const fixtures = []

afterEach(() => {
  for (const dir of fixtures.splice(0))
    rmSync(dir, { recursive: true, force: true })
})

// Traverse Task's dependencies and command tasks. A hidden dependency on a full
// test target would restore the duplicated frontend tests and cross-platform lint.
function commands(tasks, name, visited = new Set()) {
  if (visited.has(name))
    return []
  visited.add(name)
  const task = tasks[name]
  if (!task)
    throw new Error(`Unknown task: ${name}`)
  return [
    ...(task.deps ?? []).flatMap(dep => commands(tasks, typeof dep === 'string'
      ? dep
      : dep.task, visited)),
    ...(task.cmds ?? []).flatMap((cmd) => {
      if (typeof cmd === 'string')
        return [cmd]
      return cmd.task
        ? commands(tasks, cmd.task, visited)
        : [cmd.cmd]
    }),
  ]
}

// The Rust workspace of each command that runs `cargo`, in the order of the commands.
function rustWorkspacesOf(run, cargo) {
  return run.filter(command => command.includes(cargo)).map(command => /^cd (\S+) && /.exec(command)?.[1])
}

describe('native CI validation', () => {
  it('runs every isolated Go tool through its module runner', () => {
    const directTool = new RegExp(`\\bgo\\s+tool\\s+(?:${GO_TOOL_NAMES.join('|')})\\b`)
    const directCommands = []
    for (const [name, task] of Object.entries(readYaml('Taskfile.yaml').tasks)) {
      for (const entry of task.cmds ?? []) {
        const command = typeof entry === 'string'
          ? entry
          : entry.cmd
        if (typeof command === 'string' && directTool.test(command))
          directCommands.push(`${name}: ${command}`)
      }
    }
    expect(directCommands).toEqual([])
  })

  it('serializes SQL generators that compile the same Go tool on a cold cache', () => {
    const task = readYaml('Taskfile.yaml').tasks['generate-sqlc']
    expect(task.deps ?? []).toEqual([])
    expect(task.cmds).toEqual([
      { task: 'generate-sqlc-hub' },
      { task: 'generate-sqlc-worker' },
    ])
  })

  it.each(['test-frontend', 'test-frontend-native'])('builds the lightweight CLI without building the frontend before %s runs its command coverage test', (name) => {
    const tasks = readYaml('Taskfile.yaml').tasks
    const reached = new Set()
    const run = commands(tasks, name, reached)
    const build = run.findIndex(cmd => cmd.startsWith('cd backend && go build ') && cmd.includes('-tags no_embed_frontend') && cmd.endsWith(' ./cmd/leapmux'))
    const tests = run.findIndex(cmd => cmd.startsWith('cd frontend && bun run test '))
    expect(build).toBeGreaterThanOrEqual(0)
    expect(tests).toBeGreaterThan(build)
    expect(reached.has('build-frontend')).toBe(false)
    expect(reached.has('embed-frontend')).toBe(false)
  })

  it('enables -trimpath in Taskfile GOFLAGS and Dockerfile so builds share GOCACHE across worktrees', () => {
    const taskfile = readYaml('Taskfile.yaml')
    expect(String(taskfile.env?.GOFLAGS ?? '').split(/\s+/)).toContain('-trimpath')
    const dockerfile = readFileSync(resolve(root, 'docker/Dockerfile'), 'utf8')
    expect(dockerfile).toMatch(/GOFLAGS="\$\{GOFLAGS:\+\$\{GOFLAGS\} \}-trimpath"/)
  })

  // The desktop app needs the glibc of the runner that builds it. Read the
  // version of a new runner with `ldd --version`, and add it here.
  it('states the glibc version of the Linux desktop runner on each page that needs it', () => {
    const glibcOfRunner = { 'ubuntu-24.04': '2.39' }
    const runner = readYaml('.github/workflows/desktop-artifacts.yaml').jobs.linux['runs-on'].split('$')[0]
    expect(Object.keys(glibcOfRunner)).toContain(runner)
    const page = name => readFileSync(resolve(root, 'site/content/docs', name), 'utf8')
    expect(page('getting-started/installation.md')).toContain(`needs version ${glibcOfRunner[runner]} or later of glibc`)
    expect(page('workspace/computer-setup.md')).toContain(`needs version ${glibcOfRunner[runner]} or later of glibc`)
    expect(page('troubleshooting/desktop-app.md')).toContain(`version \`GLIBC_${glibcOfRunner[runner]}' not found`)
  })

  it('keeps cross-platform Go vet in full lint and Linux arm64 CI instead of repeating it during local tests', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    for (const name of ['test-backend', 'test-backend-no-docker-run', 'test-desktop-run']) {
      const testCommands = commands(tasks, name).filter(cmd => cmd.includes('run-go-tool.mjs gotestsum'))
      expect(testCommands).toHaveLength(1)
      expect(testCommands[0]).toContain('-- -vet=off ')
      // No build tag hides a test. A test that needs Docker skips itself instead.
      expect(testCommands[0]).not.toContain('-tags')
    }
    const linux = readYaml('.github/workflows/ci.yaml').jobs.linux
    for (const arch of ['amd64', 'arm64'])
      expect(linux.strategy.matrix.include.map(entry => entry.arch)).toContain(arch)
    expect(linux.steps.find(step => step.run === 'node scripts/run-test-suite.mjs native-linux task test-native-linux')?.if).toBe('matrix.role == \'test\' && matrix.arch == \'arm64\'')
    // The lint has its own job, because both together reach the time limit of a job.
    expect(linux.steps.find(step => step.run === 'task lint-native-linux')?.if).toBe('matrix.role == \'native-lint\'')
    expect(linux.strategy.matrix.include.filter(entry => entry.role === 'native-lint').map(entry => entry.arch)).toEqual(['arm64'])
    const fullLint = commands(tasks, 'lint')
    const armLint = commands(tasks, 'lint-native-linux')
    for (const module of ['backend', 'desktop/go']) {
      const hostLint = commands(tasks, module === 'backend'
        ? 'lint-backend'
        : 'lint-desktop')
      const crossLint = commands(tasks, module === 'backend'
        ? 'lint-backend-cross-os'
        : 'lint-desktop-cross-os')
      expect(hostLint).toContain(`cd ${module} && go vet ./...`)
      expect(hostLint.join('\n')).not.toContain('GOOS=')
      const crossCommand = `node scripts/run-cross-os-vet.mjs ${module} windows linux darwin`
      expect(crossLint).toContain(crossCommand)
      expect(fullLint).toContain(crossCommand)
      expect(armLint).toContain(crossCommand)
    }
  })

  it('keeps architecture-dependent tests and Go analysis on Linux arm64 without repeating portable suites', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    const native = commands(tasks, 'test-native')
    const linux = commands(tasks, 'test-native-linux')
    const lint = commands(tasks, 'lint-native-linux')
    for (const command of native) {
      // lint-desktop runs Clippy in the lint job.
      if (!command.includes('cargo clippy'))
        expect(linux).toContain(command)
    }
    for (const module of ['backend', 'desktop/go']) {
      expect(lint).toContain(`cd ${module} && node ${module === 'backend'
        ? '..'
        : '../..'}/scripts/run-go-tool.mjs golangci-lint run --allow-serial-runners ./...`)
    }
    expect(rustWorkspacesOf(lint, 'cargo clippy')).toEqual(RUST_WORKSPACES)
    // Neither job repeats the work of the other one.
    expect(linux.join('\n')).not.toMatch(/golangci-lint|go vet|run-cross-os-vet|cargo clippy/)
    expect(lint.join('\n')).not.toMatch(/gotestsum|cargo test|bun run test/)
    expect(linux.filter(command => command.includes('bun run test'))).toEqual(['cd frontend && bun run test scripts/ tests/e2e/helpers/'])
    expect(linux).toContain(MONITOR_TEST)
    expect(linux).toContain(CI_RESULTS_TEST)
    expect(linux).toContain(CACHE_NATIVE_TEST)
    expect(linux.filter(command => command !== MONITOR_TEST && command !== CI_RESULTS_TEST && command !== CACHE_NATIVE_TEST).join('\n')).not.toMatch(/bun test|run-bun-tests|bun run (?:lint|typecheck)|validate-json|renovate/)
  })

  it('tests the Worker against a companion that the same job built', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    const linux = commands(tasks, 'test-native-linux')
    const build = linux.indexOf('cd computer/rust && cargo build --locked')
    const test = linux.findIndex(command => command.includes('^TestRealFakeCompanionBinaryEndToEnd$'))
    expect(build).toBeGreaterThanOrEqual(0)
    expect(test).toBeGreaterThan(build)
    // Without the variable, the test skips when the binary is absent.
    expect(tasks['test-companion-protocol'].env).toEqual({ LEAPMUX_TEST_REQUIRE_COMPUTER: '1' })
  })

  it.each([
    '',
    'frontend-native',
    'ci-monitor',
    'tar-reader-build',
    'ci-results',
    'backend',
    'desktop-go',
    'rust-test',
    'cache-native',
    'rust-lint',
    'companion-test',
    'companion-lint',
  ])('propagates failures and stops subsequent native commands: %s', (failure) => {
    const tasks = readYaml('Taskfile.yaml').tasks
    mkdirSync(join(root, '.tmp'), { recursive: true })
    const dir = mkdtempSync(join(root, '.tmp', 'ci-native-'))
    fixtures.push(dir)
    const stages = [
      'frontend-native',
      'ci-monitor',
      'ci-results',
      'backend',
      'desktop-go',
      'rust-test',
      'rust-lint',
      'companion-test',
      'companion-lint',
    ]
    const selected = Object.fromEntries([
      'test-native',
      'test-native-core',
      'test-native-desktop',
      'test-native-computer',
      'test-frontend-native',
      'test-ci-monitor',
      'test-ci-results',
      'test-backend-no-docker-run',
      'test-desktop-run',
      'test-computer-run',
    ].map(name => [
      name,
      structuredClone(tasks[name]),
    ]))
    let index = 0
    // Retain the production orchestration. Replace compilation with a recorder
    // so the fixture can fail each test command without native toolchains.
    // Keep the build and cache task calls and give each a recorded stage.
    selected['prepare-backend'] = {
      cmds: [],
    }
    selected['build-test-tar-reader'] = {
      cmds: ['bun record.mjs tar-reader-build'],
    }
    selected['test-cache-native'] = {
      cmds: ['bun record.mjs cache-native'],
    }
    for (const name of [
      'test-frontend-native',
      'test-ci-monitor',
      'test-ci-results',
      'test-backend-no-docker-run',
      'test-desktop-run',
      'test-native-desktop',
      'test-computer-run',
      'test-native-computer',
    ]) {
      delete selected[name].deps
      selected[name].cmds = selected[name].cmds.map(cmd => typeof cmd === 'string'
        ? `bun record.mjs ${stages[index++]}`
        : cmd)
    }
    writeFileSync(join(dir, 'Taskfile.yaml'), Bun.YAML.stringify({ version: '3', tasks: selected }))
    writeFileSync(join(dir, 'record.mjs'), `import { appendFileSync } from 'node:fs'; appendFileSync('executed', process.argv[2] + '\\n'); if (process.argv[2] === process.env.FAIL_STAGE) process.exit(1)`)
    const result = spawnSync('task', ['test-native'], {
      cwd: dir,
      env: { ...process.env, FAIL_STAGE: failure },
      encoding: 'utf8',
    })
    expect(result.error).toBeUndefined()
    expect(result.status === 0, result.stdout + result.stderr).toBe(failure === '')
    const resultsStage = stages.indexOf('ci-results')
    const lintStage = stages.indexOf('rust-lint')
    // Build the reader before the archive tests. Check the cache after
    // test-desktop-run contributes its test stage, before desktop Clippy and
    // the companion stage run.
    const recorded = [
      ...stages.slice(0, resultsStage),
      'tar-reader-build',
      ...stages.slice(resultsStage, lintStage),
      'cache-native',
      ...stages.slice(lintStage),
    ]
    const executedActual = readFileSync(join(dir, 'executed'), 'utf8').trim().split('\n')
    expect(executedActual).toEqual(failure
      ? recorded.slice(0, recorded.indexOf(failure) + 1)
      : recorded)
  })

  it('runs the companion tests once in each complete test target, and never through the desktop targets', () => {
    const { tasks } = readYaml('Taskfile.yaml')
    for (const name of ['test', 'test-ci', 'test-no-docker', 'test-native', 'test-native-linux'])
      expect(rustWorkspacesOf(commands(tasks, name), 'cargo test'), name).toEqual(RUST_WORKSPACES)
    // A target with its own lint also checks the companion.
    for (const name of ['test', 'test-no-docker', 'lint-native-linux'])
      expect(rustWorkspacesOf(commands(tasks, name), 'cargo clippy'), name).toEqual(RUST_WORKSPACES)
    for (const name of ['test-desktop', 'test-desktop-run']) {
      const run = commands(tasks, name)
      expect(run.filter(command => command.includes('cd computer/rust')), name).toEqual([])
    }
  })

  // The runner's minimal Rust profile has no rustfmt, so the check needs the component.
  it('installs rustfmt in the job that checks the Rust format', () => {
    expect(commands(readYaml('Taskfile.yaml').tasks, 'lint-desktop')).toContain('cd desktop/rust && cargo fmt --check')
    const steps = readYaml('.github/workflows/ci.yaml').jobs.linux.steps
    const setup = steps.find(step => step.uses === './.github/actions/setup-build')
    expect(setup.with['rust-components'].split(',')).toContain('rustfmt')
  })

  it('lets lint-fix-desktop run on a tree with changes and no built sidecar', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    const fix = commands(tasks, 'lint-fix-desktop')
    expect(fix).toContain('cd desktop/rust && cargo clippy --fix --allow-dirty --all-targets')
    expect(fix).toContain('cd desktop/rust && cargo fmt')
    for (const command of commands(tasks, 'build-desktop-sidecar'))
      expect(fix).toContain(command)
  })

  it('lets lint-fix correct the companion on a tree with changes', () => {
    const fix = commands(readYaml('Taskfile.yaml').tasks, 'lint-fix')
    expect(fix).toContain('cd computer/rust && cargo clippy --fix --allow-dirty --all-targets')
    expect(fix).toContain('cd computer/rust && cargo fmt')
  })

  it('removes the binary and the build directory of each Rust workspace with the clean target', () => {
    const clean = commands(readYaml('Taskfile.yaml').tasks, 'clean').map(command => command.replaceAll(/\s+/g, ' '))
    for (const workspace of RUST_WORKSPACES)
      expect(clean).toContain(`rm -rf ${workspace}/target/`)
    expect(clean).toContain('rm -f leapmux-computer-use leapmux-computer-use.exe')
  })

  it('replaces the companion binary by a rename, because macOS stops a program whose file a copy overwrote', () => {
    const publish = commands(readYaml('Taskfile.yaml').tasks, 'build-computer').find(command => command.includes('target/release'))
    const temporary = /cp -f "computer\/rust\/target\/release\/\$binary" "([^"]+)"/.exec(publish)?.[1]
    expect(temporary).toBeString()
    expect(temporary).not.toBe('$binary')
    expect(publish).toEndWith(`mv -f "${temporary}" "$binary"\n`)
  })

  it('keeps native Go tests, Rust tests and Rust lint without repeated portable validation', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    const native = commands(tasks, 'test-native')
    const backendTests = native.filter(cmd => cmd.includes('cd backend && node ../scripts/run-go-tool.mjs gotestsum'))
    expect(backendTests).toHaveLength(1)
    const backendTask = tasks['test-native-core'].cmds.find(cmd => cmd.task === 'test-backend-no-docker-run')
    expect(backendTask.vars.NATIVE_TEST_TIMEOUT).toBe('{{if eq OS "windows"}}50m{{else if eq OS "darwin"}}30m{{end}}')
    expect(native.some(cmd => cmd.includes('cd desktop/go && node ../../scripts/run-go-tool.mjs gotestsum'))).toBe(true)
    expect(native).toContain('cd desktop/rust && cargo test --locked')
    // Linux compiles no code behind the macOS and Windows cfg attributes, so each native job lints both workspaces.
    for (const workspace of RUST_WORKSPACES)
      expect(native).toContain(`cd ${workspace} && cargo clippy --locked --all-targets -- -D warnings`)
    expect(rustWorkspacesOf(native, 'cargo clippy')).toEqual(RUST_WORKSPACES)
    expect(native).toContain('cd frontend && bun run test scripts/ tests/e2e/helpers/')
    expect(native).toContain(MONITOR_TEST)
    expect(native).toContain(TAR_READER_BUILD)
    expect(native).toContain(CI_RESULTS_TEST)
    expect(native.indexOf(TAR_READER_BUILD)).toBeLessThan(native.indexOf(CI_RESULTS_TEST))
    expect(native).toContain(CACHE_NATIVE_TEST)
    expect(native.filter(cmd => cmd !== MONITOR_TEST && cmd !== TAR_READER_BUILD && cmd !== CI_RESULTS_TEST && cmd !== CACHE_NATIVE_TEST).join('\n')).not.toMatch(/golangci-lint|GOOS=|run-bun-tests|bun run (?:lint|typecheck)|bun test|renovate/)
    expect(native.filter(cmd => cmd.includes('bun run test'))).toEqual(['cd frontend && bun run test scripts/ tests/e2e/helpers/'])
    // The no-Docker run tests every package. The container tests skip themselves.
    expect(backendTests[0]).toEndWith('-- -vet=off {{with .NATIVE_TEST_TIMEOUT}}-timeout={{.}} {{end}}./...')
    expect(native.some(cmd => cmd.includes('build-sidecar.mjs') || cmd.includes('go build'))).toBe(true)
  })

  // A job with multiple groups reaches its time limit when a new Rust version or Cargo.lock change starts without a cache.
  it('keeps every native test in exactly one of the core, desktop and computer tasks', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    expect(tasks['test-native'].cmds).toEqual([
      { task: 'test-native-core' },
      { task: 'test-native-desktop' },
      { task: 'test-native-computer' },
    ])
    const core = commands(tasks, 'test-native-core')
    const desktop = commands(tasks, 'test-native-desktop')
    const computer = commands(tasks, 'test-native-computer')
    const isTest = command => /gotestsum|cargo (?:test|clippy)|run-bun-tests|bun run test/.test(command)
    const tests = [...core, ...desktop, ...computer].filter(isTest)
    expect(new Set(tests).size).toBe(tests.length)
    expect(tests).toEqual(commands(tasks, 'test-native').filter(isTest))
    expect(core.filter(command => command.includes('cargo'))).toEqual([])
    for (const [crate, cmds] of [['desktop', desktop], ['computer', computer]]) {
      const cargo = cmds.filter(command => command.startsWith(`cd ${crate}/rust && cargo `))
      expect(cargo).toHaveLength(2)
      expect(cargo.some(command => command.includes('cargo test'))).toBe(true)
      expect(cargo.some(command => command.includes('cargo clippy'))).toBe(true)
      expect(cmds.filter(command => command.includes('cargo'))).toEqual(cargo)
    }
  })

  it('skips the tests that need Docker in the no-Docker run, and only there', () => {
    const taskfile = readYaml('Taskfile.yaml')
    const { tasks } = taskfile
    // storetest.SQLContainer skips its test through testutil.RequireDocker, which reads this variable.
    const docker = readFileSync(resolve(root, 'backend/internal/util/testutil/docker.go'), 'utf8')
    const name = /^const SkipDockerEnv = "(\w+)"$/m.exec(docker)?.[1]
    expect(name).toBe('LEAPMUX_TEST_SKIP_DOCKER')
    expect(tasks['test-backend-no-docker-run'].env[name]).toBe('1')
    for (const entry of ['test-native', 'test-native-linux', 'test-no-docker']) {
      const reached = new Set()
      commands(tasks, entry, reached)
      expect(reached.has('test-backend-no-docker-run'), entry).toBe(true)
    }
    // The full run on Linux amd64 fails when Docker is absent instead of skipping the container tests.
    for (const entry of ['test', 'test-ci']) {
      const full = new Set()
      commands(tasks, entry, full)
      expect(full.has('test-backend-no-docker-run'), entry).toBe(false)
    }
    expect(taskfile.env?.[name]).toBeUndefined()
    for (const [task, definition] of Object.entries(tasks)) {
      if (task !== 'test-backend-no-docker-run')
        expect(JSON.stringify(definition), task).not.toContain(name)
    }
    expect(readFileSync(resolve(root, '.github/workflows/ci.yaml'), 'utf8')).not.toContain(name)
  })

  it('limits every CI job including reusable workflows to 30 minutes, except the native desktop build shards at 40', () => {
    const ci = readYaml('.github/workflows/ci.yaml')
    for (const [name, job] of Object.entries(ci.jobs)) {
      if (!job.uses) {
        if (name === 'macos' || name === 'windows') {
          expect(job['timeout-minutes'], name).toBe(expression('matrix.shard == \'desktop\' && 40 || 30'))
          continue
        }
        expect(job['timeout-minutes'], name).toBe(30)
        continue
      }
      expect(job.with.timeout_minutes, name).toBe(30)
      const workflow = readYaml(job.uses)
      expect(workflow.on.workflow_call.inputs.timeout_minutes.type).toBe('number')
      for (const called of Object.values(workflow.jobs))
        expect(called['timeout-minutes']).toMatch(/^\$\{\{ inputs\.timeout_minutes \|\| (60|120|360) \}\}$/)
    }
  })

  it('separates Linux lint, web tests and native tests while keeping every suite', () => {
    const { steps } = readYaml('.github/workflows/ci.yaml').jobs.linux
    const condition = run => steps.find(step => step.run === run)?.if
    expect(condition('task lint')).toBe('matrix.role == \'lint\'')
    expect(condition('node scripts/run-test-suite.mjs web task test-ci-web')).toBe('matrix.role == \'web\'')
    expect(condition('node scripts/run-test-suite.mjs desktop task test-desktop-run')).toBe('matrix.role == \'build\'')
    expect(condition('node scripts/run-test-suite.mjs computer task test-computer-run')).toBe('matrix.role == \'build\'')
    const backend = steps.filter(step => step.run?.endsWith(' task test-backend-run'))
    expect(backend.map(step => [step.if, step.env.LEAPMUX_BACKEND_TEST_SHARD])).toEqual([
      ['matrix.role == \'test\' && matrix.arch == \'amd64\'', 'non-store'],
      ['matrix.role == \'store\'', 'store'],
    ])
    expect(condition('task build-backend')).toBe('matrix.role == \'test\'')
    const tasks = readYaml('Taskfile.yaml').tasks
    expect(tasks['test-ci'].cmds.map(cmd => cmd.task)).toEqual(['test-ci-web', 'test-backend-run', 'test-desktop-run', 'test-computer-run'])
    expect(tasks['test-ci-web'].cmds.map(cmd => cmd.task)).toEqual(['validate-json', 'test-scripts', 'test-frontend-run'])
  })

  it('makes an absent program or codec fail the companion tests on Linux, and installs both first', () => {
    const { steps } = readYaml('.github/workflows/ci.yaml').jobs.linux
    const at = steps.findIndex(step => step.run === 'node scripts/run-test-suite.mjs computer task test-computer-run')
    expect(steps[at].env).toEqual({ LEAPMUX_TEST_REQUIRE_LINUX_DESKTOP: '1', LEAPMUX_TEST_REQUIRE_LINUX_CODECS: '1' })
    const prepare = steps.slice(0, at).find(step => step.run?.includes('LEAPMUX_OPENH264_PATH=$library'))
    expect(prepare?.if).toBe(steps[at].if)
    const packages = /ci-apt\.sh install (.+)/.exec(prepare.run.replaceAll('\\\n', ' '))[1].split(/\s+/)
    // The package of each program that a test of the companion asks for.
    const packageOf = {
      'Xvfb': 'xvfb',
      'Xwayland': 'xwayland',
      'dbus-daemon': 'dbus-daemon',
      'gtk-launch': 'libgtk-3-bin',
      'ibus': 'ibus',
      'ibus-daemon': 'ibus',
      'python3': 'python3-gi',
      'setxkbmap': 'x11-xkb-utils',
      'sway': 'sway',
      'wl-copy': 'wl-clipboard',
      'xclip': 'xclip',
      'xrandr': 'x11-xserver-utils',
    }
    const sources = resolve(root, 'computer/rust/src/platform/linux')
    // `test_requirements::program("sway")` asks for a program. A method such as
    // `desktop.program("/bin/sh")` starts one, and needs no package.
    const programs = new Set(readdirSync(sources, { recursive: true })
      .filter(name => name.endsWith('.rs'))
      .flatMap(name => Array.from(readFileSync(join(sources, name), 'utf8').matchAll(/(?<!\.)\bprogram\(\s*"([^"]+)"/g), match => match[1])))
    expect(programs.size).toBeGreaterThan(0)
    for (const program of programs)
      expect(packages, program).toContain(packageOf[program])
  })

  it.each(['environment', 'command line'])('passes the shard from the %s to Go and prepares only the required assets', (source) => {
    const { tasks } = readYaml('Taskfile.yaml')
    mkdirSync(join(root, '.tmp'), { recursive: true })
    const dir = mkdtempSync(join(root, '.tmp', 'ci-shard-'))
    fixtures.push(dir)
    const name = 'test-native-backend-shard'
    const selected = {
      [name]: tasks[name],
      'prepare-backend': { cmds: ['bun record.mjs frontend'] },
      'prepare-backend-code': { cmds: ['bun record.mjs code'] },
      'test-backend-no-docker-run': { ...tasks['test-backend-no-docker-run'], cmds: ['bun record.mjs'] },
    }
    writeFileSync(join(dir, 'Taskfile.yaml'), Bun.YAML.stringify({ version: '3', tasks: selected }))
    writeFileSync(join(dir, 'record.mjs'), `import { appendFileSync } from 'node:fs'
appendFileSync('executed', (process.argv[2] ?? process.env.LEAPMUX_BACKEND_TEST_SHARD) + '\\n')`)
    const env = { ...process.env }
    delete env.LEAPMUX_BACKEND_TEST_SHARD
    expect(spawnSync('task', [name], { cwd: dir, env }).status).not.toBe(0)
    for (const shard of ['backend', 'slow-2-of-3']) {
      const args = [name]
      if (source === 'environment')
        env.LEAPMUX_BACKEND_TEST_SHARD = shard
      else
        args.push(`LEAPMUX_BACKEND_TEST_SHARD=${shard}`)
      const result = spawnSync('task', args, { cwd: dir, env, encoding: 'utf8' })
      expect(result.status, result.stderr).toBe(0)
    }
    expect(readFileSync(join(dir, 'executed'), 'utf8')).toBe('frontend\nbackend\ncode\nslow-2-of-3\n')
  })

  it('runs every native shard and keeps a single build cache writer per platform', () => {
    const { jobs } = readYaml('.github/workflows/ci.yaml')
    for (const [os, count] of [['macos', 3], ['windows', 12]]) {
      const numbered = Array.from({ length: count }, (_, i) => `slow-${i + 1}-of-${count}`)
      expect(jobs[os].strategy.matrix.shard).toEqual(['core', 'desktop', 'computer', 'backend', ...numbered])
      const steps = jobs[os].steps
      const nativeStep = steps.find(step => step.run === 'node scripts/run-test-suite.mjs native task test-native-core')
      const desktopStep = steps.find(step => step.run === 'node scripts/run-test-suite.mjs native-desktop task test-native-desktop')
      const computerStep = steps.find(step => step.run === 'node scripts/run-test-suite.mjs native-computer task test-native-computer')
      const heavyStep = steps.find(step => step.run === 'node scripts/run-test-suite.mjs native-backend task test-native-backend-shard')
      expect(nativeStep?.if).toBe('matrix.shard == \'core\'')
      expect(nativeStep?.env?.LEAPMUX_BACKEND_TEST_SHARD).toBe('core')
      expect(desktopStep?.if).toBe('matrix.shard == \'desktop\'')
      expect(computerStep?.if).toBe('matrix.shard == \'computer\'')
      expect(heavyStep?.if).toBe('matrix.shard != \'core\' && matrix.shard != \'desktop\' && matrix.shard != \'computer\'')
      expect(heavyStep?.env?.LEAPMUX_BACKEND_TEST_SHARD).toBe(expression('matrix.shard'))
      const setup = steps.find(step => step.uses === './.github/actions/setup-build')
      expect(setup.with['save-build-caches']).toBe(expression('github.ref == \'refs/heads/main\' && matrix.shard == \'desktop\''))
      // Only the desktop and computer shards compile Rust code, so only those shards need the Rust cache and recognition models.
      expect(setup.with['setup-desktop']).toBe(expression('matrix.shard == \'desktop\' || matrix.shard == \'computer\''))
      expect(steps.some(step => step.run === 'task test-no-docker')).toBe(false)
      for (const run of ['task build', 'task check-build-cache'])
        expect(steps.find(step => step.run === run)?.if, run).toBe('matrix.shard == \'desktop\'')
      expect(steps.find(step => step.run === 'task build-backend')?.if).toBe('matrix.shard == \'core\' || matrix.shard == \'desktop\'')
      if (os === 'windows') {
        for (const step of steps.filter(step => /^(?:task |node scripts\/run-test-suite\.mjs )/.test(step.run ?? '')))
          expect(step.shell).toBe('pwsh')
      }
    }
  })

  it.each(['linux', 'macos', 'windows'])('uploads passing and failed test results after the %s tests', (name) => {
    const { steps } = readYaml('.github/workflows/ci.yaml').jobs[name]
    const uploads = steps.filter(step => step.uses === './.github/actions/upload-test-results')
    expect(uploads).toHaveLength(1)
    expect(uploads[0].if).toBe('always()')
    const lastTest = steps.findLastIndex(step => /\btask test(?:-ci|-native(?:-linux|-core|-desktop|-computer|-backend-shard)?)?$/.test(step.run ?? ''))
    expect(lastTest).toBeGreaterThan(-1)
    expect(steps.indexOf(uploads[0])).toBeGreaterThan(lastTest)
  })

  it('uploads one compressed archive with a distinct filename per runner, matrix cell and run attempt', () => {
    const action = readYaml('.github/actions/upload-test-results/action.yaml')
    expect(action.runs.using).toBe('composite')
    const uploads = action.runs.steps.filter(step => step.uses?.startsWith('actions/upload-artifact@'))
    expect(uploads).toHaveLength(1)
    const upload = uploads[0]
    expect(upload.if).toContain('always()')
    expect(upload.if).toContain('steps.archive.outputs.archive != \'\'')
    expect(upload.uses).toMatch(/^actions\/upload-artifact@[a-f0-9]{40}$/)
    expect(upload.with['if-no-files-found']).toBe('error')
    expect(upload.with.archive).toBe(false)
    expect(upload.with.path).toBe(expression('steps.archive.outputs.archive'))
    expect(upload.with['include-hidden-files']).toBe(true)
    expect(upload.with['retention-days']).toBeGreaterThan(0)
    expect(upload.with['retention-days']).toBeLessThanOrEqual(14)
    const archive = action.runs.steps.find(step => step.id === 'archive')
    expect(archive.if).toBe('always()')
    expect(archive.run).toBe('node scripts/archive-test-results.mjs')
    expect(archive.env.TEST_RESULTS_ARCHIVE_NAME).toContain(expression('strategy.job-index || \'0\''))
    expect(archive.env.TEST_RESULTS_ARCHIVE_NAME).toEndWith('.tar.gz')
    for (const context of [
      'github.job',
      'runner.os',
      'runner.arch',
      'github.run_attempt',
    ])
      expect(archive.env.TEST_RESULTS_ARCHIVE_NAME).toContain(expression(context))
  })

  it.each(['linux', 'macos', 'windows'])('monitors the %s runner on request, from before the cache restorations to the end of the job', (name) => {
    const job = readYaml('.github/workflows/ci.yaml').jobs[name]
    const steps = job.steps
    const monitor = 'bun scripts/ci-resource-monitor.mjs'
    const stop = steps.findIndex(step => step.uses === './.github/actions/ci-resource-monitor' && step.with.mode === 'stop')
    const setupIndex = steps.findIndex(step => step.uses === './.github/actions/setup-build')
    const setup = steps[setupIndex]
    const tests = steps.findIndex(step => /\btask test(?:-ci|-native(?:-core|-desktop|-linux)?)?$/.test(step.run ?? ''))
    // The job keeps only the stop step; the start moved into the setup.
    expect(steps.filter(step => step.uses === './.github/actions/ci-resource-monitor')).toHaveLength(1)
    expect(stop).toBe(steps.length - 1)
    expect(tests).toBeGreaterThan(setupIndex)
    // The repository variable CI_RESOURCE_MONITOR switches the monitor on,
    // and the setup starts it before the APT installation and the caches.
    expect(setup.with['monitor-resources']).toBe(expression('vars.CI_RESOURCE_MONITOR == \'true\''))
    const setupSteps = readYaml('.github/actions/setup-build/action.yaml').runs.steps
    const bunSetup = setupSteps.findIndex(step => step.name === 'Setup Bun')
    const start = setupSteps.findIndex(step => step.name === 'Start the resource monitor')
    const aptRestore = setupSteps.findIndex(step => step.id === 'apt-restore')
    expect(bunSetup).toBeGreaterThan(0)
    expect(start).toBe(bunSetup + 1)
    expect(aptRestore).toBeGreaterThan(start)
    expect(setupSteps[start].if).toBe('inputs.monitor-resources == \'true\'')
    expect(setupSteps[start].with.mode).toBe('start')
    // The stop step runs last and after a failure, so it prints the log of every job that GitHub keeps.
    expect(steps[stop].if).toBe('always() && vars.CI_RESOURCE_MONITOR == \'true\'')
    const action = readYaml('.github/actions/ci-resource-monitor/action.yaml')
    expect(action.inputs.mode.required).toBe(true)
    expect(action.runs.using).toBe('composite')
    expect(action.runs.steps).toHaveLength(1)
    const invocation = action.runs.steps[0]
    expect(invocation.if).toBe('always()')
    expect(invocation.shell).toBe(expression('runner.os == \'Windows\' && \'pwsh\' || \'bash\''))
    expect(invocation['working-directory']).toBe(expression('github.workspace'))
    expect(invocation.env.GH_TOKEN).toBe(expression('github.token'))
    expect(invocation.env.MONITOR_HEAD_SHA).toBe(expression('github.event.pull_request.head.sha || github.sha'))
    expect(invocation.run).toBe(`${monitor} "${expression('inputs.mode')}"`)
    expect(job.permissions.checks).toBe('write')
    expect(existsSync(resolve(root, 'scripts/ci-resource-monitor.mjs'))).toBe(true)
  })
})
