import { spawnSync } from 'node:child_process'
import { chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { delimiter, join, posix, relative, resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it } from 'bun:test'
import { cacheKey, cacheKinds, cachePolicy, rootActivePath, validateCacheKey } from './cache-policy.mjs'
import { canonicalToolNames, cliToolsBinDir, toolIdentityHash } from './download-cli-tools.mjs'
import { GO_TOOL_NAMES } from './go-tools.mjs'
import { needsNotice } from './notice-inputs.mjs'
import { createStoredZip, git, gitRepository, scratchDirectories, writeFiles } from './test-support.mjs'

const root = resolve(import.meta.dirname, '..')
const scratch = scratchDirectories()
afterEach(scratch.cleanup)
const fixture = () => scratch.create('actions-test')

// Put the directory of fake commands first INSIDE the script. A fake
// directory at the front of the spawn PATH is not enough: Git for Windows'
// bin\bash.exe launcher puts its own mingw64\bin and usr\bin before the PATH
// that it receives. A fake for a command that Git ships, such as `date` or
// `base64`, then loses to the real command. cygpath converts the Windows path
// for MSYS bash. Other platforms have no cygpath and use the path as it is.
const fakeBinPrelude = 'PATH="$(cygpath -u "$ACTIONS_TEST_FAKE_BIN" 2>/dev/null || printf \'%s\' "$ACTIONS_TEST_FAKE_BIN"):$PATH"\n'

function runShell(script, dir, extra = {}, fakeBin) {
  const prelude = fakeBin === undefined
    ? ''
    : fakeBinPrelude
  return spawnSync('bash', [
    '--noprofile',
    '--norc',
    '-e',
    '-o',
    'pipefail',
    '-c',
    prelude + script,
  ], {
    cwd: dir,
    encoding: 'utf8',
    env: {
      ...inheritedEnvironment(),
      GITHUB_ENV: join(dir, 'environment'),
      GITHUB_OUTPUT: join(dir, 'output'),
      GITHUB_PATH: join(dir, 'path'),
      ...(fakeBin === undefined
        ? {}
        : { ACTIONS_TEST_FAKE_BIN: fakeBin }),
      ...extra,
    },
  })
}

// GitHub expressions remain literal text until the runner evaluates the workflow.
function expression(body) {
  return `\${{ ${body} }}`
}

function outputFile(dir, file = 'output') {
  const path = join(dir, file)
  return existsSync(path)
    ? readFileSync(path, 'utf8')
    : ''
}

/** The `name=value` records of a runner file such as GITHUB_OUTPUT. */
function fields(text) {
  return Object.fromEntries(text.trim().split('\n').filter(Boolean).map((line) => {
    const split = line.indexOf('=')
    return [
      line.slice(0, split),
      line.slice(split + 1),
    ]
  }))
}

function yaml(relPath) {
  return Bun.YAML.parse(readFileSync(join(root, relPath), 'utf8'))
}

function raw(relPath) {
  return readFileSync(join(root, relPath), 'utf8')
}

const workflowFiles = readdirSync(join(root, '.github/workflows'))
  .filter(name => name.endsWith('.yaml'))
  .map(name => `.github/workflows/${name}`)

const actionFiles = readdirSync(join(root, '.github/actions'), { withFileTypes: true })
  .filter(entry => entry.isDirectory())
  .map(entry => `.github/actions/${entry.name}/action.yaml`)

/**
 * The variables that a GitHub Actions job holds outside a simulated step,
 * besides the RUNNER_* and GITHUB_* variables that the runner sets:
 * - each variable that a step of this repository writes to GITHUB_ENV
 * - each pin of versions.env, which load-versions writes there
 */
const JOB_STATE_VARIABLES = new Set([
  ...[
    ...workflowFiles,
    ...actionFiles,
  ].flatMap(file => [
    ...raw(file).matchAll(/\becho\s+["']?([A-Z_][A-Z0-9_]*)=/g),
  ].map(match => match[1])),
  ...[
    ...raw('versions.env').matchAll(/^([A-Z_][A-Z0-9_]*)=/gm),
  ].map(match => match[1]),
])

/**
 * The environment of this test process without the job state of a CI job
 * that runs it. A simulated step inherits only this, so a test behaves the
 * same on a developer machine and inside a CI job, and passes each job value
 * that it reads.
 */
function inheritedEnvironment() {
  return Object.fromEntries(Object.entries(process.env).filter(([name]) =>
    !name.startsWith('RUNNER_') && !name.startsWith('GITHUB_') && !JOB_STATE_VARIABLES.has(name)))
}

function jobSteps(doc) {
  const out = []
  for (const [jobName, job] of Object.entries(doc.jobs ?? {})) {
    for (const step of job.steps ?? []) out.push({ jobName, step })
  }
  return out
}

/** Every step of a workflow or of a composite action (`runs.steps`). */
function allSteps(doc) {
  if (doc.jobs)
    return jobSteps(doc)
  return (doc.runs?.steps ?? []).map(step => ({ jobName: '', step }))
}

/** The steps of a composite action. */
function actionSteps(relPath) {
  return yaml(relPath).runs?.steps ?? []
}

/** The `FROM` line of each Dockerfile stage: its `AS <name>` and its index. */
function dockerStageStarts() {
  const lines = raw('docker/Dockerfile').split('\n')
  const starts = []
  for (const [index, line] of lines.entries()) {
    const match = line.match(/^FROM(?:\s+--platform=\S+)?\s+\S+(?:\s+AS\s+(\S+))?\s*$/i)
    if (match)
      starts.push({ name: match[1], index })
  }
  return { lines, starts }
}

/** The names of the Dockerfile's stages, in their order. */
function dockerStageNames() {
  return dockerStageStarts().starts.map(entry => entry.name)
}

/** The lines of one Dockerfile stage, keyed by its `AS <name>`. */
function dockerStage(name) {
  const { lines, starts } = dockerStageStarts()
  const stage = starts.find(entry => entry.name === name)
  expect(stage).toBeDefined()
  const next = starts.find(entry => entry.index > stage.index)
  return lines.slice(stage.index + 1, next ? next.index : lines.length)
}

function argLine(lines, arg) {
  return lines.findIndex(line => new RegExp(`^ARG\\s+${arg}(\\s|=|$)`).test(line))
}

function cachePaths(step) {
  return String(step.with.path).split('\n').map(line => line.trim()).filter(Boolean)
}

describe('runShell', () => {
  it('runs a fake command before the system command of the same name', () => {
    const dir = fixture()
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'date'), '#!/bin/sh\nprintf "fake date\\n"\n')
    chmodSync(join(bin, 'date'), 0o755)
    // Start the shell with the system directories first, as Git for Windows'
    // bin\bash.exe launcher does with its own usr\bin. On Windows that launcher
    // reorders PATH by itself.
    const systemFirst = process.platform === 'win32'
      ? process.env.PATH
      : ['/usr/bin', '/bin', process.env.PATH].join(delimiter)
    const result = runShell('date', dir, { PATH: systemFirst }, bin)
    expect(result.status, result.stderr).toBe(0)
    expect(result.stdout).toBe('fake date\n')
  })
})

describe('cache and pin invariants of the GitHub Actions workflows', () => {
  it('downloads every Dockerfile asset with a curl that fails on an error and retries a transient one', () => {
    // BusyBox wget never retries, so one 5xx answer of a release CDN failed
    // the image build.
    const dockerfile = raw('docker/Dockerfile')
    expect(dockerfile).not.toMatch(/\bwget\b/)
    const downloads = dockerfile.split('\n').filter(line => /\bcurl\s+-/.test(line))
    expect(downloads.length).toBeGreaterThanOrEqual(5)
    for (const line of downloads)
      expect(line, line.trim()).toContain('curl -fsSL --retry 10 --retry-all-errors ')
  })

  it('retries each apt fetch of the Dockerfile', () => {
    // apt-get update reports an unreachable mirror only as a warning, so the
    // install that follows failed with "Unable to locate package" when
    // archive.ubuntu.com timed out once.
    const commands = raw('docker/Dockerfile').split('\n').filter(line => !line.trimStart().startsWith('#')).join('\n')
    const calls = [
      ...commands.matchAll(/apt-get\b[^&\n\\]*/g),
    ].map(match => match[0])
    expect(calls.length).toBeGreaterThanOrEqual(4)
    for (const call of calls)
      expect(call).toMatch(/^apt-get -o Acquire::Retries=10 (update|install)\b/)
  })

  it('runs container build tools on the builder platform and cross-compiles the requested target', () => {
    const dockerfile = raw('docker/Dockerfile')
    for (const stage of ['node', 'tools']) {
      const declaration = dockerfile.split('\n').find(line => new RegExp(`\\sAS ${stage}$`).test(line))
      expect(declaration).toContain(`--platform=\${BUILDPLATFORM}`)
    }
    expect(dockerfile).toContain(`FROM \${BASE_IMAGE}`)
    expect(dockerfile).toContain(`GOOS=\${TARGETOS} GOARCH=\${TARGETARCH}`)
    expect(String(yaml('Taskfile.yaml').tasks['build-backend-docker'].cmds)).toContain('CGO_ENABLED=0')
  })
  it('uses the prepared builder for every Docker cache and build operation', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const operations = steps.filter(step => String(step.uses).startsWith('docker/build-push-action@') || String(step.uses).startsWith('reproducible-containers/buildkit-cache-dance@'))
    // Dependency injection, Go snapshot import, the tools stage, the lean image,
    // the browser image, and Go snapshot export.
    expect(operations).toHaveLength(6)
    for (const step of operations) expect(step.with.builder).toBe(expression('inputs.builder'))
  })

  it('supplies each local action input and reads only its declared outputs', () => {
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      const steps = allSteps(yaml(file))
      for (const { jobName, step } of steps) {
        if (!String(step.uses).startsWith('./.github/actions/'))
          continue
        const target = yaml(`${step.uses.slice(2)}/action.yaml`)
        for (const name of Object.keys(step.with ?? {})) {
          expect(target.inputs, `${file}: ${step.name}: ${name}`).toHaveProperty(name)
        }
        for (const [name, input] of Object.entries(target.inputs ?? {})) {
          if (input.required && input.default === undefined)
            expect(step.with, `${file}: ${step.name}: ${name}`).toHaveProperty(name)
        }
        if (!step.id)
          continue
        const pattern = new RegExp(`steps\\.${step.id}\\.outputs\\.([\\w-]+)`, 'g')
        for (const sibling of steps.filter(entry => entry.jobName === jobName)) {
          for (const match of JSON.stringify(sibling.step).matchAll(pattern)) {
            expect(target.outputs, `${file}: ${step.id}: ${match[1]}`).toHaveProperty(match[1])
          }
        }
      }
    }
  })

  it('serializes native and Docker cache writers through their post steps', () => {
    const ci = yaml('.github/workflows/ci.yaml')
    const groups = []
    for (const name of ['linux', 'macos', 'windows']) {
      const job = ci.jobs[name]
      // Each platform job can publish its resource monitor to a check run.
      expect(job.permissions).toEqual({ contents: 'read', actions: 'write', checks: 'write' })
      expect(job.concurrency['cancel-in-progress']).toBe(false)
      expect(job.concurrency.queue).toBe('max')
      expect(job.concurrency.group).toContain(expression('github.ref'))
      groups.push(job.concurrency.group)
      const prune = job.steps.find(step => step.uses === './.github/actions/prune-build-cache')
      expect(prune['continue-on-error'] ?? false).toBe(false)
    }
    expect(new Set(groups).size).toBe(3)
    expect(ci.jobs.linux.concurrency.group).toContain(expression('matrix.arch'))
    expect(ci.jobs.docker.permissions).toEqual({ contents: 'read' })
    const docker = yaml('.github/workflows/publish-container.yaml').jobs.build
    expect(docker.concurrency).toEqual({ 'group': `compiled-go-docker-${expression('matrix.variant')}-${expression('matrix.arch')}`, 'cancel-in-progress': false, 'queue': 'max' })
    expect(docker.permissions.actions).toBe('write')
  })

  for (const [file, stepName] of [
    ['setup-build', 'Locate the Go build caches'],
    ['setup-docker-build', 'Define the build inputs'],
  ]) {
    it(`refreshes the ${file} Go cache key each UTC week`, () => {
      const step = actionSteps(`.github/actions/${file}/action.yaml`).find(entry => entry.name === stepName)
      const keys = []
      const prefixes = []
      for (const week of ['2026-W53', '2027-W01', '2027-W01']) {
        const dir = fixture()
        const bin = join(dir, 'bin')
        mkdirSync(bin)
        for (const [name, body] of Object.entries({
          go: 'printf "%s\\n" "$FIXTURE_GOCACHE"',
          date: 'printf "%s\\n" "$FIXTURE_WEEK"',
        })) {
          writeFileSync(join(bin, name), `#!/bin/sh\n${body}\n`)
          chmodSync(join(bin, name), 0o755)
        }
        const run = step.run
          .replaceAll(/\$\{\{\s*hashFiles\([^)]*\)\s*\}\}/g, 'a'.repeat(64))
          .replaceAll('node scripts/cache-snapshot.mjs', `node '${root}/scripts/cache-snapshot.mjs'`)
        const result = runShell(run, dir, {
          FIXTURE_GOCACHE: join(dir, 'go-cache'),
          FIXTURE_WEEK: week,
          CACHE_WEEK: week,
          CACHE_IMAGE: 'ubuntu24',
          RUNNER_OS: 'Linux',
          RUNNER_ARCH: 'ARM64',
          GOLANG_VERSION: '1.27.1',
          GITHUB_REF: 'refs/heads/main',
          GITHUB_EVENT_NAME: 'push',
          RUNNER_TEMP: dir,
          COMMIT_HASH: `fixture-${keys.length}`,
          ARCH: 'arm64',
          VARIANT: 'alpine',
          SAVE_CACHES: 'true',
          ALPINE_IMAGE: 'alpine:fixture',
        }, bin)
        expect(result.status, result.stderr).toBe(0)
        const output = outputFile(dir)
        keys.push(/^key=(.*)$/m.exec(output)?.[1])
        prefixes.push(/^restore-prefix=(.*)$/m.exec(output)?.[1])
        expect(keys.at(-1)).toEndWith(`-${week}`)
      }
      expect(keys[0]).not.toBe(keys[1])
      expect(keys[1]).toBe(keys[2])
      expect(new Set(prefixes).size).toBe(1)
      expect(prefixes[0]).not.toContain('2026-W53')
      expect(prefixes[0]).not.toContain('2027-W01')
    })
  }

  it('keeps the arguments of the runtime stage out of the builder stage', () => {
    expect(dockerStage('builder').some(line => line.startsWith('ARG S6_OVERLAY_VERSION'))).toBe(false)
  })

  it('maps each image OS family to its base image and shared-cache ownership', () => {
    const steps = actionSteps('.github/actions/setup-docker-build/action.yaml')
    const validate = steps.find(step => step.name === 'Validate the inputs')
    const plan = steps.find(step => step.name === 'Define the build inputs')
    const bin = join(fixture(), 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'date'), '#!/bin/sh\nprintf "2027-W01\\n"\n')
    chmodSync(join(bin, 'date'), 0o755)
    const run = plan.run
      .replaceAll(/\$\{\{\s*hashFiles\([^)]*\)\s*\}\}/g, 'a'.repeat(64))
      .replaceAll('node scripts/cache-snapshot.mjs', `node '${root}/scripts/cache-snapshot.mjs'`)
    for (const [variant, base, writesShared] of [
      [
        'alpine',
        'alpine:fixture',
        'true',
      ],
      [
        'ubuntu',
        'ubuntu:fixture',
        'false',
      ],
    ]) {
      const dir = fixture()
      expect(runShell(validate.run, dir, { VARIANT: variant, ARCH: 'arm64', RUNNER_ARCH: 'ARM64' }).status).toBe(0)
      const result = runShell(run, dir, {
        VARIANT: variant,
        ARCH: 'arm64',
        SAVE_CACHES: 'true',
        GITHUB_REF: 'refs/heads/main',
        GITHUB_EVENT_NAME: 'push',
        ALPINE_IMAGE: 'alpine:fixture',
        UBUNTU_IMAGE: 'ubuntu:fixture',
        CACHE_IMAGE: 'ubuntu24',
        RUNNER_OS: 'Linux',
        RUNNER_ARCH: 'ARM64',
        GOLANG_VERSION: '1.27.1',
        RUNNER_TEMP: dir,
        COMMIT_HASH: 'fixture',
      }, bin)
      expect(result.status, result.stderr).toBe(0)
      const output = outputFile(dir)
      expect(/^BASE_IMAGE=(.*)$/m.exec(output)?.[1], variant).toBe(base)
      // Only the Alpine OS family job of a main-branch push saves the shared
      // caches, so two builds never write one cache.
      expect(/^writes-shared=(.*)$/m.exec(output)?.[1], variant).toBe(writesShared)
    }
    for (const bad of ['alpine-browser', 'debian-browser']) {
      const refused = runShell(validate.run, fixture(), { VARIANT: bad, ARCH: 'arm64', RUNNER_ARCH: 'ARM64' })
      expect(refused.status).not.toBe(0)
      expect(refused.stderr).toContain('variant must be alpine or ubuntu')
    }
  })

  it('makes the lean runtime stage the last stage of the Dockerfile, and builds runtime-browser from runtime-base', () => {
    // A build without `--target` builds the last stage: the sandboxed lean runtime image.
    const stages = dockerStageNames()
    expect(stages.at(-1)).toBe('runtime')
    expect(stages).toContain('runtime-base')
    expect(stages).toContain('runtime-browser')
    expect(raw('docker/Dockerfile')).toMatch(/^FROM runtime-base AS runtime-browser$/m)
    expect(raw('docker/Dockerfile')).toMatch(/^FROM runtime-base AS runtime$/m)
    const browser = dockerStage('runtime-browser')
    for (const setting of ['WORKER', 'HUB']) {
      expect(browser.join('\n')).toContain(`LEAPMUX_${setting}_BROWSER_EXECUTABLE=/usr/local/bin/leapmux-browser`)
      expect(browser.join('\n')).toContain(`LEAPMUX_${setting}_BROWSER_NO_SANDBOX=true`)
      // A container has no display, so its browser runs without windows.
      expect(browser.join('\n')).toContain(`LEAPMUX_${setting}_BROWSER_WINDOW=off`)
    }
    // The stage ends with the browser's own check, so an image whose browser
    // cannot start, or sends traffic of its own, fails to build.
    const instructions = browser.join('\n').split(/\n(?=[A-Z]+ )/)
    expect(instructions.at(-1)).toStartWith('RUN ')
    expect(instructions.at(-1)).toContain('leapmux daemon worker browser check --stray-traffic')
    expect(dockerStage('runtime-base').join('\n')).not.toContain('BROWSER')
    expect(dockerStage('runtime').join('\n')).not.toContain('BROWSER')
  })

  it('preserves complete diagnostics and continues after command failures', () => {
    const dir = fixture()
    mkdirSync(join(dir, 'scripts'))
    writeFileSync(join(dir, 'scripts', 'diagnose-linuxdeploy.sh'), raw('scripts/diagnose-linuxdeploy.sh'))
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    for (const [name, body] of Object.entries({
      gcc: 'for ((i=0; i<150; i++)); do printf "diagnostic-%s\\n" "$i"; done\nexit 17',
      go: 'printf "CGO fixture\\n"\nexit 18',
    })) {
      writeFileSync(join(bin, name), `#!/usr/bin/env bash\n${body}\n`)
      chmodSync(join(bin, name), 0o755)
    }
    const result = runShell('bash scripts/diagnose-linuxdeploy.sh', dir, { HOME: dir }, bin)
    expect(result.status, result.stderr).toBe(0)
    expect(result.stdout).toContain('No linuxdeploy AppImage exists')
    expect(result.stdout).toContain('No AppDir exists')
    expect(result.stdout).toContain('No sidecar exists')
    const logs = join(dir, '.tmp', 'linuxdeploy-diagnostics')
    const compiler = readFileSync(join(logs, 'gcc-version.log'), 'utf8')
    expect(compiler).toContain('diagnostic-0\n')
    expect(compiler).toContain('diagnostic-149\n')
    expect(compiler).toEndWith('EXIT: 17\n')
    expect(readFileSync(join(logs, 'cgo.log'), 'utf8')).toBe('CGO fixture\nEXIT: 18\n')
    expect(readFileSync(join(logs, 'arm64-loader.log'), 'utf8')).toMatch(/EXIT: \d+\n$/)
  })
  it('diagnoses the linuxdeploy that Tauri downloaded, with the staged GStreamer plugins', () => {
    const dir = fixture()
    mkdirSync(join(dir, 'scripts'))
    writeFileSync(join(dir, 'scripts', 'diagnose-linuxdeploy.sh'), raw('scripts/diagnose-linuxdeploy.sh'))
    const machine = spawnSync('uname', ['-m'], { encoding: 'utf8' }).stdout.trim()
    const cache = join(dir, '.cache', 'tauri')
    mkdirSync(cache, { recursive: true })
    const linuxdeploy = join(cache, `linuxdeploy-07333c6-${machine}.AppImage`)
    writeFileSync(linuxdeploy, `#!/usr/bin/env bash\nprintf "extract=%s plugins=%s args=%s\\n" "$APPIMAGE_EXTRACT_AND_RUN" "\${GSTREAMER_PLUGINS_DIR:-}" "$*"\n`)
    chmodSync(linuxdeploy, 0o755)
    mkdirSync(join(dir, 'desktop', 'rust', 'target', 'release', 'bundle', 'appimage', 'leapmux-desktop.AppDir'), { recursive: true })
    const result = runShell('bash scripts/diagnose-linuxdeploy.sh', dir, { HOME: dir })
    expect(result.status, result.stderr).toBe(0)
    expect(result.stdout).not.toContain('No linuxdeploy AppImage exists')
    const logs = join(dir, '.tmp', 'linuxdeploy-diagnostics')
    expect(readFileSync(join(logs, 'linuxdeploy-version.log'), 'utf8')).toBe('extract=1 plugins= args=--version\nEXIT: 0\n')
    const direct = readFileSync(join(logs, 'direct-linuxdeploy.log'), 'utf8')
    expect(direct).toContain(`plugins=${join(dir, 'desktop', 'rust', 'target', 'leapmux-gstreamer-plugins')}`)
    expect(direct).toContain('--plugin gtk --plugin gstreamer')
  })
  it('restores the Docker Go snapshot before the build and saves it only after the export', () => {
    const helper = actionSteps('.github/actions/build-output-cache/action.yaml')
    // The restore action is restore-only: publication lives in the save
    // action, so no implicit post step can publish an archive.
    expect(helper).toHaveLength(4)
    expect(helper[0].id).toBe('paths')
    expect(helper[1].uses).toStartWith('actions/cache/restore@')
    expect(helper[2].id).toBe('activate')
    expect(helper[2].run).toContain('scripts/cache-snapshot.mjs activate')
    const buildSteps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const dances = buildSteps.filter(step => String(step.uses ?? '').startsWith('reproducible-containers/buildkit-cache-dance'))
    // Injection only: the explicit export stage replaces the dance's
    // automatic post extraction.
    expect(dances).toHaveLength(1)
    for (const dance of dances)
      expect(dance.with['skip-extraction']).toBe(true)
    const exportStep = buildSteps.find(step => step.name === 'Export the Go build cache')
    expect(exportStep.with.target).toBe('go-cache-files')
    expect(exportStep.with['no-cache-filters']).toBeUndefined()
    expect(exportStep.with['build-args']).toContain('GO_CACHE_EXPORT_TOKEN=')
    const exportOutput = ['type=tar,dest=${', '{ runner.temp }}/docker-go-build.tar'].join('')
    expect(exportStep.with.outputs).toBe(exportOutput)
    expect(exportStep.with.provenance).toBe(false)
    expect(exportStep.with.sbom).toBe(false)
    expect(exportStep.if).toBe('inputs.writes-shared == \'true\' && inputs.write-snapshot == \'true\'')
    const extractStep = buildSteps.find(step => step.name === 'Extract the exported Go build cache')
    expect(extractStep).toBeDefined()
    expect(extractStep.if).toBe(exportStep.if)
    expect(buildSteps.indexOf(extractStep)).toBe(buildSteps.indexOf(exportStep) + 1)
    const testIndex = buildSteps.findIndex(step => step.name === 'Test the image')
    const browserTestIndex = buildSteps.findIndex(step => step.name === 'Test the browser image')
    expect(browserTestIndex).toBeGreaterThan(testIndex)
    expect(buildSteps.indexOf(exportStep)).toBeGreaterThan(browserTestIndex)
    for (const [file, jobName, reader] of [
      ['ci.yaml', 'docker', true],
      ['publish-container.yaml', 'build', false],
    ]) {
      const steps = yaml(`.github/workflows/${file}`).jobs[jobName].steps
      const setupIndex = steps.findIndex(step => step.uses === './.github/actions/setup-docker-build')
      const restoreIndex = steps.findIndex(step => step.uses === './.github/actions/build-output-cache')
      const buildIndex = steps.findIndex(step => step.uses === './.github/actions/build-docker-image')
      const saveIndex = steps.findIndex(step => step.name === 'Save the Docker Go build outputs snapshot')
      const pruneIndex = steps.findIndex(step => step.uses === './.github/actions/prune-build-cache')
      expect(setupIndex).toBeGreaterThanOrEqual(0)
      expect(restoreIndex).toBeGreaterThan(setupIndex)
      expect(buildIndex).toBeGreaterThan(restoreIndex)
      const restore = steps[restoreIndex]
      expect(restore.with.kind).toBe('docker-go')
      expect(restore.with.key).toBe(expression('steps.setup.outputs.cache-key'))
      if (reader) {
        // The pull-request job is a pure reader with no save and no prune.
        expect(restore.with.writer).toBe(expression('steps.setup.outputs.writes-shared'))
        expect(restore.with['restore-keys']).toBe(expression('steps.setup.outputs.cache-prefix'))
        expect(saveIndex).toBe(-1)
        expect(pruneIndex).toBe(-1)
        continue
      }
      // A writer passes no fallback and publishes after the export, and the
      // pruner follows a ready save only.
      expect(restore.with.writer).toBe(expression('steps.setup.outputs.writes-shared'))
      expect(restore.with['restore-keys']).toBeUndefined()
      expect(saveIndex).toBeGreaterThan(buildIndex)
      expect(steps[saveIndex].with).toEqual({
        kind: 'docker-go',
        key: expression('steps.setup.outputs.cache-key'),
      })
      expect(steps[saveIndex].if).toBe('steps.setup.outputs.writes-shared == \'true\' && steps.go-cache.outputs.save-required == \'true\'')
      expect(pruneIndex).toBeGreaterThan(saveIndex)
      expect(steps[pruneIndex].if).toBe('steps.setup.outputs.writes-shared == \'true\' && steps.go-cache-save.outputs.result == \'ready\'')
      expect(steps[pruneIndex].with).toEqual({
        key: expression('steps.setup.outputs.cache-key'),
        prefix: expression('steps.setup.outputs.cache-prefix'),
      })
      const build = steps[buildIndex]
      expect(build.with['write-snapshot']).toBe(expression('steps.go-cache.outputs.save-required'))
      expect(build.with['cache-path']).toBe(expression('steps.setup.outputs.cache-path'))
      expect(build.with.builder).toBe(expression('steps.setup.outputs.builder'))
      expect(build.with['build-args']).toBe(expression('steps.setup.outputs.build-args'))
    }
    // The pruner remains a node action whose post step deletes by ID.
    const pruning = yaml('.github/actions/prune-build-cache/action.yaml')
    expect(pruning.runs['post-if']).toBe('success()')
    expect(pruning.runs.using).toBe('node24')
    for (const phase of ['main', 'post'])
      expect(existsSync(resolve(root, '.github/actions/prune-build-cache', pruning.runs[phase]))).toBe(true)
  })
  it('writes validated image digests under their original artifact layout', () => {
    const action = actionSteps('.github/actions/upload-docker-digest/action.yaml')
    const digest = `sha256:${'a'.repeat(64)}`
    for (const variant of [
      'alpine',
      'ubuntu',
      'alpine-browser',
      'ubuntu-browser',
    ]) {
      for (const arch of ['amd64', 'arm64']) {
        const dir = fixture()
        expect(runShell(action[0].run, dir, {
          DIGEST: digest,
          VARIANT: variant,
          ARCH: arch,
          RUNNER_TEMP: dir,
        }).status).toBe(0)
        expect(readFileSync(join(dir, 'digests', variant, arch), 'utf8')).toBe(`${digest}\n`)
      }
    }
    for (const invalid of [
      { DIGEST: '' },
      { DIGEST: `${digest}\ninjected` },
      { VARIANT: '../outside' },
      { VARIANT: 'debian' },
      { ARCH: 'x86' },
    ]) {
      const dir = fixture()
      expect(runShell(action[0].run, dir, {
        DIGEST: digest,
        VARIANT: 'alpine',
        ARCH: 'amd64',
        RUNNER_TEMP: dir,
        ...invalid,
      }).status).not.toBe(0)
      expect(existsSync(join(dir, 'digests'))).toBe(false)
    }
    expect(action[1].with['retention-days']).toBe(1)
    const callers = yaml('.github/workflows/publish-container.yaml').jobs.build.steps.filter(step => step.uses === './.github/actions/upload-docker-digest')
    expect(callers.map(step => ({
      digest: step.with.digest,
      variant: step.with.variant,
      artifact: step.with['artifact-name'],
    }))).toEqual([
      {
        digest: expression('steps.build.outputs.digest'),
        variant: expression('matrix.variant'),
        artifact: `digest-${expression('matrix.variant')}-${expression('matrix.arch')}`,
      },
      {
        digest: expression('steps.build.outputs.browser-digest'),
        variant: `${expression('matrix.variant')}-browser`,
        artifact: `digest-${expression('matrix.variant')}-browser-${expression('matrix.arch')}`,
      },
    ])
  })

  it('continues credential cleanup after a keychain deletion failure', () => {
    const dir = fixture()
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'security'), '#!/bin/sh\nexit 19\n')
    chmodSync(join(bin, 'security'), 0o755)
    const keychain = join(dir, 'test.keychain')
    const key = join(dir, 'test.p8')
    writeFileSync(keychain, 'fixture')
    writeFileSync(key, 'fixture')
    expect(runShell(raw('scripts/cleanup-apple-signing.sh'), dir, {
      KEYCHAIN_PATH: keychain,
      APPLE_API_KEY_P8_PATH: key,
    }, bin).status).toBe(0)
    expect(existsSync(key)).toBe(false)
    expect(runShell(raw('scripts/cleanup-apple-signing.sh'), dir, { KEYCHAIN_PATH: '', APPLE_API_KEY_P8_PATH: '' }).status).toBe(0)
  })
  it('serializes complete releases and checks out the current main branch', () => {
    const release = yaml('.github/workflows/release.yaml')
    expect(release.concurrency).toEqual({ 'group': 'release', 'cancel-in-progress': false, 'queue': 'max' })
    const checkout = release.jobs.release.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(checkout.with.ref).toBe('refs/heads/main')
  })

  for (const conflict of ['branch', 'tag', 'none']) {
    it(`publishes the release refs atomically with ${conflict} conflict`, () => {
      const dir = fixture()
      const remote = join(dir, 'remote')
      const local = join(dir, 'release')
      gitRepository(remote, { bare: true })
      gitRepository(local)
      writeFileSync(join(local, 'versions.env'), 'VERSION=1.2.3-dev\n')
      git(local, ['add', 'versions.env'])
      git(local, ['commit', '-m', 'chore: Set the initial version'])
      const initial = git(local, ['rev-parse', 'HEAD'])
      git(local, ['remote', 'add', 'origin', remote])
      git(local, ['push', '-u', 'origin', 'main'])
      writeFileSync(join(local, 'versions.env'), 'VERSION=1.2.3\n')
      git(local, ['commit', '-am', 'chore: Release v1.2.3'])
      const releaseCommit = git(local, ['rev-parse', 'HEAD'])
      git(local, ['tag', 'v1.2.3'])
      writeFileSync(join(local, 'versions.env'), 'VERSION=1.2.4-dev\n')
      git(local, ['commit', '-am', 'chore: Bump version to 1.2.4-dev'])
      let expectedMain = initial
      if (conflict === 'branch') {
        const other = join(dir, 'other')
        gitRepository(other)
        git(other, ['remote', 'add', 'origin', remote])
        git(other, ['fetch', 'origin', 'main'])
        git(other, ['reset', '--hard', 'origin/main'])
        writeFileSync(join(other, 'unrelated'), 'another writer\n')
        git(other, ['add', 'unrelated'])
        git(other, ['commit', '-m', 'test: Add another change'])
        git(other, ['push', 'origin', 'main'])
        expectedMain = git(other, ['rev-parse', 'HEAD'])
      }
      if (conflict === 'tag')
        git(remote, ['update-ref', 'refs/tags/v1.2.3', initial])
      const steps = yaml('.github/workflows/release.yaml').jobs.release.steps
      const push = steps.find(step => step.name === 'Push version commits and release tag')
      const result = runShell(push.run.replaceAll(expression('inputs.version'), '1.2.3'), local, { RELEASE_ADMIN_TOKEN: 'fixture-token' })
      expect(result.status === 0).toBe(conflict === 'none')
      if (conflict === 'none') {
        expect(git(remote, ['rev-parse', 'refs/heads/main'])).toBe(git(local, ['rev-parse', 'HEAD']))
        expect(git(remote, ['rev-parse', 'refs/tags/v1.2.3'])).toBe(releaseCommit)
        expect(git(remote, ['show', 'main:versions.env'])).toBe('VERSION=1.2.4-dev')
        expect(git(remote, ['show', 'v1.2.3:versions.env'])).toBe('VERSION=1.2.3')
      }
      else {
        expect(git(remote, ['rev-parse', 'refs/heads/main'])).toBe(expectedMain)
        const tag = spawnSync('git', ['rev-parse', '--verify', 'refs/tags/v1.2.3'], { cwd: remote, encoding: 'utf8' })
        if (conflict === 'tag')
          expect(tag.stdout.trim()).toBe(initial)
        else expect(tag.status).not.toBe(0)
      }
    })
  }
  it('deploys the site with the locked wrangler, installed without install scripts', () => {
    const steps = yaml('.github/workflows/publish-site.yaml').jobs.publish.steps
    const tasks = yaml('Taskfile.yaml').tasks
    const index = name => steps.findIndex(step => step.name === name)
    const setupNodeIndex = steps.findIndex(step => String(step.uses).startsWith('actions/setup-node@'))
    const setupTask = steps[index('Setup Task')]
    const build = steps[index('Build and validate the documentation site')]
    const deploy = steps[index('Deploy to Cloudflare Workers')]

    expect(setupTask).toMatchObject({
      uses: './.github/actions/setup-cli-tools',
      with: { tools: 'task' },
    })
    expect(index('Setup Task')).toBeGreaterThan(setupNodeIndex)
    expect(index('Build and validate the documentation site')).toBeGreaterThan(index('Setup Task'))
    expect(index('Deploy to Cloudflare Workers')).toBeGreaterThan(index('Build and validate the documentation site'))
    expect(build).toMatchObject({
      run: 'task site',
      env: {
        GITHUB_TOKEN: expression('github.token'),
        SITE_REQUIRE_RELEASE_MANIFEST: 'true',
        FRONTEND_INSTALL_IGNORE_SCRIPTS: 'true',
      },
    })

    // task site is the single source of truth for building, indexing, and verifying the site.
    const siteCmds = tasks.site.cmds
    const validateIndex = siteCmds.findIndex(cmd => cmd?.task === 'validate-json')
    const installSiteIndex = siteCmds.findIndex(cmd => cmd?.task === 'install-site-deps')
    const hugoIndex = siteCmds.indexOf('cd site && GOWORK=off go tool hugo --gc --minify --cleanDestinationDir')
    const configRefIndex = siteCmds.indexOf('bun scripts/generate-config-reference.mjs')
    const pagefindIndex = siteCmds.findIndex(cmd => typeof cmd === 'string' && cmd.includes('./node_modules/.bin/pagefind'))
    const pruneIndex = siteCmds.findIndex(cmd => typeof cmd === 'string' && cmd.includes('rm -f site/public/pagefind/pagefind-ui.js'))
    const asciinemaMkdirIndex = siteCmds.indexOf('mkdir -p site/public/vendor/asciinema-player')
    const asciinemaCopyIndex = siteCmds.findIndex(cmd => typeof cmd === 'string' && cmd.includes('cp site/node_modules/asciinema-player/dist/bundle/asciinema-player.min.js'))
    const verifyIndex = siteCmds.indexOf('bun scripts/verify-site.mjs')

    expect(validateIndex).toBeGreaterThanOrEqual(0)
    expect(installSiteIndex).toBeGreaterThanOrEqual(0)
    expect(hugoIndex).toBeGreaterThan(validateIndex)
    expect(hugoIndex).toBeGreaterThan(installSiteIndex)
    expect(configRefIndex).toBeGreaterThan(hugoIndex)
    expect(pagefindIndex).toBeGreaterThan(hugoIndex)
    const pagefindCmd = siteCmds[pagefindIndex]
    for (const selector of [
      'a[href="#content"]',
      '.hextra-page-context-menu',
      '.lm-table-filter',
      'article > main#content > div:first-child:not(.content)',
    ])
      expect(pagefindCmd).toContain(selector)
    expect(pruneIndex).toBeGreaterThan(pagefindIndex)
    expect(asciinemaMkdirIndex).toBeGreaterThan(hugoIndex)
    expect(asciinemaCopyIndex).toBeGreaterThan(asciinemaMkdirIndex)
    expect(verifyIndex).toBeGreaterThan(configRefIndex)
    expect(verifyIndex).toBeGreaterThan(pruneIndex)
    expect(verifyIndex).toBeGreaterThan(asciinemaCopyIndex)
    expect(tasks['install-site-deps'].cmds).toContain('cd site && bun install --frozen-lockfile --ignore-scripts')
    const frontendInstallCmd = tasks['install-frontend-deps'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('bun install'))
    expect(frontendInstallCmd).toContain('{{if eq .FRONTEND_INSTALL_IGNORE_SCRIPTS "true"}} --ignore-scripts{{end}}')
    expect(deploy).toMatchObject({ 'working-directory': 'site', 'run': './node_modules/.bin/wrangler deploy' })
    // The site snapshots replace setup-go's combined cache: downloads and
    // build outputs restore separately, a writer builds from an empty build
    // cache on a miss, and both saves run before the deploy step receives
    // the Cloudflare token.
    const setupGo = steps.find(step => String(step.uses).startsWith('actions/setup-go@'))
    expect(String(setupGo.with.cache)).toBe('false')
    const moduleRestore = steps.find(step => step.name === 'Restore the site module downloads')
    expect(moduleRestore.uses).toBe('./.github/actions/dependency-caches')
    expect(moduleRestore.with).toEqual({
      'go': 'true',
      'go-scope': 'site',
      'bun': 'false',
      'populate': 'true',
    })
    const buildRestore = steps.find(step => step.name === 'Restore the site build outputs')
    expect(buildRestore.uses).toBe('./.github/actions/build-output-cache')
    expect(buildRestore.with.kind).toBe('site-go')
    expect(buildRestore.with.key).toBe(expression('steps.site-key.outputs.key'))
    const siteKey = steps.find(step => step.id === 'site-key')
    expect(siteKey.env.CACHE_HASH).toBe(expression('hashFiles(\'site/go.mod\', \'site/go.sum\')'))
    expect(siteKey.run).toContain('key --kind site-go')
    expect(buildRestore.with.writer).toBe('true')
    // The workflow runs only on main, so every job is a writer and passes
    // no fallback.
    expect(buildRestore.with['restore-keys']).toBeUndefined()
    const buildSave = steps.find(step => step.name === 'Save the site build outputs snapshot')
    expect(buildSave.uses).toBe('./.github/actions/save-cache-snapshot')
    expect(buildSave.with).toEqual({ kind: 'site-go', key: buildRestore.with.key })
    expect(buildSave.if).toBe('steps.site-go-restore.outputs.save-required == \'true\'')
    expect(index('Build and validate the documentation site')).toBeGreaterThan(index('Restore the site build outputs'))
    expect(index('Save the site build outputs snapshot')).toBeGreaterThan(index('Build and validate the documentation site'))
    expect(index('Save the site build outputs snapshot')).toBeLessThan(steps.indexOf(deploy))
    // The publish job is the one writer of the processed site images: it passes no fallback,
    // and it saves before the deploy step receives the Cloudflare token.
    const resourcesKey = steps.find(step => step.id === 'site-resources-key')
    expect(resourcesKey.env.CACHE_HASH).toBe(expression('hashFiles(\'site/go.mod\', \'site/go.sum\')'))
    expect(resourcesKey.run).toContain('key --kind site-resources')
    const resourcesRestore = steps.find(step => step.id === 'site-resources-restore')
    expect(resourcesRestore.with).toEqual({
      kind: 'site-resources',
      key: expression('steps.site-resources-key.outputs.key'),
      writer: 'true',
    })
    const resourcesSave = steps.find(step => step.name === 'Save the processed site images snapshot')
    expect(resourcesSave.with).toEqual({ kind: 'site-resources', key: resourcesRestore.with.key })
    expect(resourcesSave.if).toBe('steps.site-resources-restore.outputs.save-required == \'true\'')
    expect(index('Build and validate the documentation site')).toBeGreaterThan(index('Restore the processed site images'))
    expect(index('Save the processed site images snapshot')).toBeGreaterThan(index('Build and validate the documentation site'))
    expect(index('Save the processed site images snapshot')).toBeLessThan(steps.indexOf(deploy))
    expect(deploy.env).toEqual({
      CLOUDFLARE_API_TOKEN: expression('secrets.CLOUDFLARE_API_TOKEN'),
      CLOUDFLARE_ACCOUNT_ID: expression('secrets.CLOUDFLARE_ACCOUNT_ID'),
      WRANGLER_SEND_METRICS: 'false',
    })
    // site/bun.lock pins the whole tree, and the release-age check reads it.
    expect(JSON.parse(raw('site/package.json')).devDependencies.wrangler).toMatch(/^\d+\.\d+\.\d+$/)
  })

  it('covers every transitive site Mermaid module in prepare-site-diagrams.sources and every site task input in publish-site.yaml', async () => {
    const tasks = yaml('Taskfile.yaml').tasks
    const publishPaths = yaml('.github/workflows/publish-site.yaml').on.push.paths
    const publishGlobs = publishPaths.map(pattern => new Bun.Glob(pattern))

    // 1. Trace the real local import graph of prepare-site-diagrams.mjs and mermaidCard.ts.
    const [scriptBuild, cardBuild] = await Promise.all([
      Bun.build({
        entrypoints: [
          resolve(root, 'scripts/prepare-site-diagrams.mjs'),
        ],
        target: 'bun',
        metafile: true,
        write: false,
      }),
      Bun.build({
        entrypoints: [
          resolve(root, 'frontend/src/site/mermaidCard.ts'),
        ],
        target: 'browser',
        metafile: true,
        write: false,
      }),
    ])
    const transitiveInputs = new Set()
    for (const built of [scriptBuild, cardBuild]) {
      expect(built.success, built.logs.map(l => l.message).join('\n')).toBe(true)
      for (const inputPath of Object.keys(built.metafile.inputs)) {
        const rel = relative(root, resolve(root, inputPath)).replace(/\\/g, '/')
        if (!rel.startsWith('..') && !rel.includes('node_modules/'))
          transitiveInputs.add(rel)
      }
    }
    expect(transitiveInputs.size).toBeGreaterThan(0)

    const prepSources = tasks['prepare-site-diagrams'].sources
    const prepIncludes = prepSources.filter(entry => typeof entry === 'string').map(pattern => new Bun.Glob(pattern))
    const prepExcludes = prepSources
      .filter(entry => entry && typeof entry === 'object' && typeof entry.exclude === 'string')
      .map(entry => new Bun.Glob(entry.exclude))
    const matchesPrepareSource = path =>
      prepIncludes.some(glob => glob.match(path)) && !prepExcludes.some(glob => glob.match(path))

    const missingInTask = [...transitiveInputs].sort().filter(path => !matchesPrepareSource(path))
    expect(missingInTask).toEqual([])

    const missingInputsInWorkflow = [...transitiveInputs].sort().filter(path => !publishGlobs.some(glob => glob.match(path)))
    expect(missingInputsInWorkflow).toEqual([])

    // 2. Walk the transitive closure of site-producing tasks and verify publish-site.yaml paths cover every non-generated source.
    // validate-json validates repo-wide backend/testdata JSON outside the site; install-frontend-deps's site-relevant
    // manifests (package.json, bun.lock, bunfig.toml, .npmrc, patches) are declared on prepare-site-diagrams and generate-frontend-icons.
    const nonSiteSubtasks = new Set(['validate-json', 'install-frontend-deps'])
    const visited = new Set()
    const generatedGlobs = []
    const siteSources = new Set()
    const walkSiteTasks = (taskName) => {
      if (visited.has(taskName) || nonSiteSubtasks.has(taskName) || !tasks[taskName])
        return
      visited.add(taskName)
      const taskDef = tasks[taskName]
      for (const gen of taskDef.generates ?? []) {
        if (typeof gen === 'string')
          generatedGlobs.push(new Bun.Glob(gen))
      }
      for (const src of taskDef.sources ?? []) {
        if (typeof src === 'string')
          siteSources.add(src)
      }
      for (const dep of taskDef.deps ?? []) {
        walkSiteTasks(typeof dep === 'string'
          ? dep
          : dep.task)
      }
      for (const cmd of taskDef.cmds ?? []) {
        if (cmd && typeof cmd === 'object' && typeof cmd.task === 'string')
          walkSiteTasks(cmd.task)
      }
    }
    walkSiteTasks('site')

    const toProbePath = pattern =>
      pattern
        .replace(/\*\*\/\*\.\*/g, 'sub/file.txt')
        .replace(/\*\*\/\*(\.[a-z0-9]+)/gi, 'sub/file$1')
        .replace(/\*\*\/\*/g, 'sub/file')
        .replace(/\*/g, 'x')

    const missingInWorkflow = []
    for (const src of [...siteSources].sort()) {
      const probe = toProbePath(src)
      if (generatedGlobs.some(glob => glob.match(probe)))
        continue
      if (!publishGlobs.some(glob => glob.match(probe)))
        missingInWorkflow.push(src)
    }
    expect(missingInWorkflow).toEqual([])
  })

  // CI reads the snapshot that the site publish job writes, and never saves one, so the
  // publish job stays the one writer of the kind.
  it('restores the processed site images as a reader before CI builds the site', () => {
    const steps = yaml('.github/workflows/ci.yaml').jobs.linux.steps
    const at = name => steps.findIndex(step => step.name === name)
    const key = steps.find(step => step.id === 'site-resources-key')
    expect(key.run).toContain('key --kind site-resources')
    expect(key.run).toContain('restore-keys --kind site-resources')
    const restore = steps[at('Restore the processed site images')]
    expect(restore.uses).toBe('./.github/actions/build-output-cache')
    expect(restore.with).toEqual({
      'kind': 'site-resources',
      'key': expression('steps.site-resources-key.outputs.key'),
      'restore-keys': expression('steps.site-resources-key.outputs.restore-keys'),
      'writer': 'false',
    })
    expect(at('Restore the processed site images')).toBeLessThan(at('Build and validate the documentation site'))
    expect(JSON.stringify(steps.filter(step => step.uses === './.github/actions/save-cache-snapshot'))).not.toContain('site-resources')
  })

  it('builds the macOS disk image tools with the node-gyp that the frontend lockfile pins', () => {
    const task = yaml('Taskfile.yaml').tasks['prepare-dmg-tools']
    expect(task.sources).toContain('frontend/bun.lock')
    expect(task.cmds).toContain('cd frontend/node_modules/macos-alias && node ../node-gyp/bin/node-gyp.js rebuild')
    expect(JSON.parse(raw('frontend/package.json')).devDependencies).toHaveProperty('node-gyp')
  })

  it('deploys changes to every tracked external Hugo mount and the tool versions', () => {
    const paths = yaml('.github/workflows/publish-site.yaml').on.push.paths
    const matches = file => paths.some(pattern => new Bun.Glob(pattern).match(file))
    const tasks = yaml('Taskfile.yaml').tasks
    const generatedIcons = tasks['generate-frontend-icons'].generates
    const siteSourceGlobs = tasks.site.sources
      .filter(entry => typeof entry === 'string')
      .map(pattern => new Bun.Glob(pattern))
    const matchesSiteSource = file => siteSourceGlobs.some(glob => glob.match(file))
    let checkedExternalMounts = 0
    for (const mount of yaml('site/hugo.yaml').module.mounts) {
      if (!mount.source.startsWith('../'))
        continue
      const target = mount.source.slice(3)
      if (generatedIcons.includes(target))
        continue
      checkedExternalMounts += 1
      const probe = statSync(resolve(root, target)).isDirectory()
        ? `${target}/changed.json`
        : target
      expect(matches(probe), target).toBe(true)
      expect(matchesSiteSource(probe), `Taskfile tasks.site.sources: ${target}`).toBe(true)
    }
    expect(checkedExternalMounts).toBeGreaterThan(0)
    expect(matches('versions.env')).toBe(true)
    expect(matches('scripts/generate-config-reference.mjs')).toBe(true)
    expect(matches('site/content/docs/agents/chat.md')).toBe(true)
    expect(matches('backend/cmd/leapmux/main.go')).toBe(false)
  })

  it('deploys changes to the inputs of every generated site icon and verifies the built files', () => {
    const workflow = yaml('.github/workflows/publish-site.yaml')
    const paths = workflow.on.push.paths.map(pattern => new Bun.Glob(pattern))
    const tasks = yaml('Taskfile.yaml').tasks
    const iconTask = tasks['generate-frontend-icons']
    const generatedMounts = yaml('site/hugo.yaml').module.mounts.filter(mount =>
      mount.source.startsWith('../') && iconTask.generates.includes(mount.source.slice(3)))
    expect(generatedMounts.length).toBeGreaterThan(0)
    for (const mount of generatedMounts) {
      const icon = mount.source.slice(3)
      const published = mount.target.replace(/^static\//, '')
      expect(iconTask.generates).toContain(icon)
      expect(raw('scripts/verify-site-favicons.mjs'), icon).toContain(icon)
      expect(raw('scripts/verify-site-favicons.mjs'), published).toContain(published)
    }
    for (const source of iconTask.sources) {
      const probe = source.replace('/**/*', '/changed.patch')
      expect(paths.some(pattern => pattern.match(probe)), source).toBe(true)
    }
    for (const requiredPath of [
      'Taskfile.yaml',
      'scripts/validate-json.mjs',
      'scripts/verify-site.mjs',
      'scripts/verify-site-favicons.mjs',
      'scripts/built-site.mjs',
      '.github/actions/setup-cli-tools/action.yaml',
    ])
      expect(paths.some(pattern => pattern.match(requiredPath)), requiredPath).toBe(true)

    expect(tasks.site.deps).toContain('generate-frontend-icons')
    expect(tasks.site.deps).toContain('prepare-site-diagrams')
    const diagramTask = tasks['prepare-site-diagrams']
    for (const source of diagramTask.sources) {
      if (typeof source !== 'string')
        continue
      const probe = source
        .replace('/**/*.md', '/docs/changed.md')
        .replace('/**/*', '/changed.ts')
      expect(paths.some(pattern => pattern.match(probe)), source).toBe(true)
    }
    const steps = workflow.jobs.publish.steps
    const names = steps.map(step => step.name)
    const build = names.indexOf('Build and validate the documentation site')
    expect(build).toBeGreaterThan(-1)
    expect(steps[build].run).toBe('task site')
    expect(build).toBeLessThan(names.indexOf('Deploy to Cloudflare Workers'))
  })

  it('requires the exact main branch before checkout or release writes', () => {
    const steps = yaml('.github/workflows/release.yaml').jobs.release.steps
    expect(steps[0].name).toBe('Validate release branch')
    for (const ref of [
      'refs/heads/main',
      'refs/heads/Main',
      'refs/heads/MAIN',
      'refs/tags/main',
      'refs/heads/main-feature',
      '',
    ]) {
      const result = runShell(steps[0].run, fixture(), { GITHUB_REF: ref })
      expect(result.error).toBeUndefined()
      expect(result.status === 0).toBe(ref === 'refs/heads/main')
    }
  })

  it('validates canonical release versions before it derives the next version', () => {
    const steps = yaml('.github/workflows/release.yaml').jobs.release.steps
    const validate = steps.find(step => step.name === 'Validate version format')
    const derive = steps.find(step => step.id === 'next')
    expect(steps.indexOf(validate)).toBeLessThan(steps.findIndex(step => String(step.run).includes('git commit')))
    const cases = [
      ['0.0.0', '0.0.1-dev'],
      ['1.2.8', '1.2.9-dev'],
      ['1.2.77', '1.2.78-dev'],
      ['255.255.65534', '255.255.65535-dev'],
      ...[
        '',
        '1.2.08',
        '1.2.077',
        '01.2.3',
        '1.02.3',
        '256.0.0',
        '0.256.0',
        '0.0.65535',
        '1.2.9223372036854775807',
        '1.2.-1',
        ' 1.2.3',
        '1.2.3\n2.3.4',
        '1.2.$(false)',
      ].map(value => [value, null]),
    ]
    for (const [version, expected] of cases) {
      const dir = fixture()
      const script = `${validate.run}\n${derive.run.replaceAll(expression('inputs.version'), `\${VERSION_INPUT}`)}`
      const result = runShell(script, dir, { VERSION_INPUT: version })
      expect(result.error).toBeUndefined()
      expect(result.status === 0, version).toBe(expected !== null)
      expect(outputFile(dir)).toBe(expected === null
        ? ''
        : `dev_version=${expected}\n`)
    }
  })

  it('registers the API key for cleanup before a failed decode', () => {
    const dir = fixture()
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'base64'), '#!/bin/sh\nprintf fake-private-prefix\nexit 17\n')
    chmodSync(join(bin, 'base64'), 0o755)
    const steps = actionSteps('.github/actions/apple-signing-setup/action.yaml')
    const register = steps.find(step => String(step.run).includes('KEYCHAIN_PATH=') && !String(step.run).includes('security '))
    const key = steps.find(step => String(step.run).includes('P8='))
    const certificate = steps.find(step => step.name === 'Import Developer ID certificate')
    expect(steps.indexOf(register)).toBeLessThan(steps.indexOf(key))
    expect(steps.indexOf(register)).toBeLessThan(steps.indexOf(certificate))
    const env = { RUNNER_TEMP: dir, APPLE_API_KEY_P8_BASE64: 'fixture' }
    expect(runShell(register.run, dir, env, bin).status).toBe(0)
    const exported = Object.fromEntries(outputFile(dir, 'environment').trim().split('\n').map((line) => {
      const index = line.indexOf('=')
      return [
        line.slice(0, index),
        line.slice(index + 1),
      ]
    }))
    const result = runShell(key.run, dir, {
      ...env,
      ...exported,
    }, bin)
    expect(result.status).not.toBe(0)
    // The fake decoder wrote this partial output, so the step ran the fake.
    expect(readFileSync(join(dir, 'apple_api.p8'), 'utf8')).toBe('fake-private-prefix')
    if (process.platform !== 'win32')
      expect(statSync(join(dir, 'apple_api.p8')).mode & 0o777).toBe(0o600)
    const cleanup = yaml('.github/workflows/desktop-artifacts.yaml').jobs['macos-app-sign'].steps.find(step => step.name === 'Cleanup')
    const cleanupScript = cleanup.run.startsWith('bash scripts/')
      ? raw(cleanup.run.slice('bash '.length).trim())
      : cleanup.run
    expect(runShell(cleanupScript, dir, {
      ...env,
      ...exported,
    }, bin).status).toBe(0)
    expect(existsSync(join(dir, 'apple_api.p8'))).toBe(false)
    for (const job of ['macos-app-sign', 'macos-cli-sign']) {
      const step = yaml('.github/workflows/desktop-artifacts.yaml').jobs[job].steps.find(entry => entry.name === 'Cleanup')
      expect(step.if).toBe('always()')
      expect(step.run).toBe('bash scripts/cleanup-apple-signing.sh')
    }
  })
  it('builds desktop artifacts on the images that CI tests', () => {
    const ci = yaml('.github/workflows/ci.yaml')
    const desktop = yaml('.github/workflows/desktop-artifacts.yaml')
    for (const jobName of ['linux', 'macos', 'windows']) {
      expect(desktop.jobs[jobName]['runs-on']).toBe(ci.jobs[jobName]['runs-on'])
    }
  })

  it('checks out the supplied release ref in every artifact job', () => {
    const { 'compare-macos-helpers': comparison, ...artifacts } = yaml('.github/workflows/desktop-artifacts.yaml').jobs
    expect(comparison.needs).toEqual(['macos-app-sign', 'macos-cli-sign'])
    for (const signingJob of comparison.needs) {
      const signing = artifacts[signingJob]
      expect(signing.outputs.helper).toBe(expression('steps.identity.outputs.helper'))
      expect(signing.steps.find(step => step.id === 'identity').run).toContain('macos-helper-identity.sh')
    }
    expect(Object.keys(artifacts)).toHaveLength(5)
    for (const job of Object.values(artifacts)) {
      const checkout = job.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
      expect(checkout.with.ref).toBe(expression('inputs.ref'))
    }
  })

  it('keeps per-commit build args out of the toolchain layers', () => {
    const copyIndex = dockerStage('builder').findIndex(line => /^COPY\s+\.\s+\.\s*$/.test(line))
    expect(copyIndex).toBeGreaterThanOrEqual(0)
    for (const arg of ['VERSION', 'COMMIT_HASH', 'COMMIT_TIME']) {
      expect(argLine(dockerStage('builder'), arg)).toBeGreaterThan(copyIndex)
      expect(argLine(dockerStage('tools'), arg)).toBe(-1)
    }
  })

  it('fills only cache mounts that the Dockerfile declares', () => {
    const targets = new Set()
    for (const step of actionSteps('.github/actions/build-docker-image/action.yaml')) {
      if (!String(step.uses ?? '').startsWith('reproducible-containers/buildkit-cache-dance'))
        continue
      for (const target of Object.values(JSON.parse(step.with['cache-map']))) targets.add(target)
    }
    expect(targets.size).toBeGreaterThan(0)
    const mounts = new Set()
    for (const line of dockerStage('builder')) {
      for (const match of line.matchAll(/--mount=type=cache,target=([^,\s]+)/g)) mounts.add(match[1])
    }
    for (const target of targets) expect(mounts.has(target)).toBe(true)
  })

  it('exports only the final-image layers for the Docker image cache', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const byName = new Map(steps.map(step => [step.name, step]))
    const tools = byName.get('Build the tools stage')
    expect(tools?.with?.target).toBe('tools')
    expect(String(tools?.with?.['cache-to'] ?? '')).toContain('mode=max')
    const image = byName.get('Build the image')
    expect(image?.with?.target).toBe('runtime')
    expect(String(image?.with?.['cache-to'] ?? '')).toContain('mode=min')
    const browserImage = byName.get('Build the browser image')
    expect(browserImage?.with?.target).toBe('runtime-browser')
    expect(String(browserImage?.with?.['cache-to'] ?? '')).toContain('mode=min')
    expect(String(browserImage?.with?.['cache-from'] ?? '')).toContain(`type=gha,scope=${expression('inputs.variant')}-browser-${expression('inputs.arch')}`)
    expect(String(browserImage?.with?.['cache-from'] ?? '')).toContain(`type=gha,scope=${expression('inputs.variant')}-${expression('inputs.arch')}`)
    for (const step of steps) {
      if (String(step.with?.['cache-to'] ?? '').includes('mode=max')) {
        expect(step.name).toBe('Build the tools stage')
      }
    }
  })

  it('reuses the shared tool layers before importing the restored Go snapshot', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const imported = steps.find(step => step.with?.target === 'go-cache-import')
    const tools = steps.find(step => step.with?.target === 'tools')
    expect(tools.with['cache-from']).toContain('scope=tools-')
    expect(imported.with['cache-from']).toBe(tools.with['cache-from'])
    expect(imported.with['cache-to']).toBeUndefined()
  })

  it('allows cache export failures while retaining fatal Docker build failures', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const builds = steps.filter(step => String(step.uses).startsWith('docker/build-push-action@'))
    // Go snapshot import, the tools stage, the lean image, the browser image,
    // and Go snapshot export.
    expect(builds).toHaveLength(5)
    for (const step of builds) {
      if (step.with['cache-to'] !== undefined)
        expect(String(step.with['cache-to'])).toContain('ignore-error=true')
      expect(step['continue-on-error']).not.toBe(true)
    }
  })

  it('keeps cross-OS archives inside the workspace', () => {
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      for (const { step } of allSteps(yaml(file))) {
        if (String(step.with?.enableCrossOsArchive ?? '') !== 'true')
          continue
        for (const path of cachePaths(step)) {
          expect(path.startsWith('~')).toBe(false)
          expect(path.startsWith('/')).toBe(false)
          expect(path.includes('${{')).toBe(false)
        }
      }
    }
  })

  it('leaves Go module caching out of setup-go', () => {
    const step = actionSteps('.github/actions/setup-build/action.yaml')
      .find(entry => entry.name === 'Setup Go')
    expect(String(step?.with?.cache ?? '')).toBe('false')
  })

  it('installs protoc, buf and Task through the cached tool snapshot', () => {
    // A tool installed outside ./.github/actions/setup-cli-tools downloads
    // its binaries on every build and hides them from the cli-tools archive.
    const uncached = /uses:\s*(?:arduino\/setup-task|arduino\/setup-protoc|bufbuild\/buf-action)@/
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      for (const line of raw(file).split('\n'))
        expect(line, `${file}: ${line.trim()}`).not.toMatch(uncached)
    }
  })

  it('saves the Tauri tools only from a job that ran the packaging build', () => {
    // Only `task build` downloads the tools. A job that saves without it
    // occupies the key with an empty archive, and no later job can replace it.
    let saves = 0
    for (const file of workflowFiles) {
      for (const [name, { steps = [] }] of Object.entries(yaml(file).jobs ?? {})) {
        const save = steps.find(step => step.uses === './.github/actions/save-cache-snapshot' && step.with.kind === 'tauri-tools')
        if (!save)
          continue
        saves++
        const label = `${file}: ${name}`
        const build = steps.find(step => step.run === 'task build')
        expect(build, label).toBeDefined()
        expect(steps.indexOf(build), label).toBeLessThan(steps.indexOf(save))
        if (build.if === undefined)
          continue
        // A job without the desktop setup never asks for a save, so the build
        // condition can sit on the setup instead of on the save.
        const setup = steps.find(step => step.uses === './.github/actions/setup-build')
        if (setup.with['setup-desktop'] === expression(build.if))
          continue
        expect(build.id, label).toBe('build')
        expect(save.if, label).toContain('steps.build.outcome == \'success\'')
      }
    }
    expect(saves).toBeGreaterThan(0)
  })

  it('installs the test browser of every native test job through its cached snapshot', () => {
    // A browser install outside ./.github/actions/install-test-browser
    // downloads the pinned archive, about 200 MB, on every run.
    const action = '.github/actions/install-test-browser/action.yaml'
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      if (file === action)
        continue
      for (const { step } of allSteps(yaml(file)))
        expect(String(step.run ?? ''), `${file}: ${step.name}`).not.toMatch(/browser\s+install/)
    }
    const { jobs } = yaml('.github/workflows/ci.yaml')
    for (const name of ['linux', 'macos', 'windows']) {
      const steps = jobs[name].steps
      const install = steps.findIndex(step => step.uses === './.github/actions/install-test-browser')
      expect(install, name).toBeGreaterThanOrEqual(0)
      // The install runs the leapmux binary that an earlier build step wrote.
      const build = steps.findIndex(step => /\btask build(?:-backend)?\b/.test(String(step.run ?? '')))
      expect(build, name).toBeGreaterThanOrEqual(0)
      expect(build, name).toBeLessThan(install)
      // Only this shard of a sharded job runs the tests that need the browser.
      if (name !== 'linux')
        expect(steps[install].if, name).toBe('matrix.shard == \'core\'')
    }
    const [locate, restore, install, save] = actionSteps(action)
    expect(locate.env.INSTALL_RECIPE_HASH).toContain('\'backend/internal/worker/browser/chrome-for-testing.sha256\'')
    expect(restore.uses).toBe('./.github/actions/build-output-cache')
    expect(restore.with).toEqual({
      kind: 'chrome-for-testing',
      key: expression('steps.locate.outputs.key'),
      writer: 'true',
    })
    // The install reads the directory that the snapshot policy resolves, so a
    // restored browser is the one that it finds.
    expect(install.env.BROWSER_DIR).toBe(expression('steps.restore.outputs.active-path'))
    expect(save.uses).toBe('./.github/actions/save-cache-snapshot')
    expect(save.if).toBe('steps.restore.outputs.save-required == \'true\'')
    expect(save.with).toEqual({
      kind: 'chrome-for-testing',
      key: expression('steps.restore.outputs.cache-key'),
    })
  })

  it('assigns each command substitution before a step echoes it', () => {
    // `set -e` sees the status of `echo`, never of a `$(command)` inside its
    // arguments. `echo "key=$(node …)"` therefore writes `key=` and goes on
    // when the command fails, and a later step fails with a vaguer message.
    // An assignment fails the step at the command that failed.
    const hidden = /\b(?:echo|printf)\b.*\$\((?!\()/
    let scanned = 0
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      for (const { step } of allSteps(yaml(file))) {
        for (const line of String(step.run ?? '').split('\n')) {
          scanned++
          expect(line, `${file}: ${line.trim()}`).not.toMatch(hidden)
        }
      }
    }
    expect(scanned).toBeGreaterThan(100)
    expect('echo "key=$(node x)"').toMatch(hidden)
    expect('echo "next=$((patch + 1))"').not.toMatch(hidden)
  })

  /**
   * Each step list that runs ./.github/actions/setup-cli-tools: the steps of
   * one workflow job, or of one composite action.
   */
  function cliToolsCallers() {
    const lists = []
    for (const file of workflowFiles) {
      for (const [jobName, job] of Object.entries(yaml(file).jobs ?? {}))
        lists.push({ where: `${file} ${jobName}`, steps: job.steps ?? [] })
    }
    for (const file of actionFiles) {
      lists.push({
        where: file,
        steps: actionSteps(file),
      })
    }
    return lists.flatMap(({ where, steps }) => steps
      .map((step, index) => ({ where, steps, step, index }))
      .filter(({ step }) => step.uses === './.github/actions/setup-cli-tools'))
  }

  it('sets up the pinned Node.js before each setup-cli-tools step', () => {
    // The action runs its scripts with node. The runner image's own Node
    // is not the NODE_VERSION pin.
    const callers = cliToolsCallers()
    expect(callers.length).toBeGreaterThan(0)
    for (const { where, steps, index } of callers) {
      const node = steps.slice(0, index).find(step => String(step.uses).startsWith('actions/setup-node@'))
      expect(node?.with?.['node-version'], where).toBe(expression('env.NODE_VERSION'))
    }
  })

  it('installs Task in each setup-cli-tools step that a later task command needs', () => {
    const defaultTools = yaml('.github/actions/setup-cli-tools/action.yaml').inputs.tools.default
    let checked = 0
    for (const { where, steps, step, index } of cliToolsCallers()) {
      const tools = canonicalToolNames(step.with?.tools ?? defaultTools)
      const runsTask = steps.slice(index + 1).some(later => /^[ \t]*task\s/m.test(String(later.run ?? '')))
      if (runsTask) {
        checked++
        expect(tools, where).toContain('task')
      }
    }
    expect(checked).toBeGreaterThan(0)
  })

  /**
   * Every local file that a composite action reaches: each local action that
   * it uses, each script that a step runs with node or bun, and each module
   * that such a script imports, statically, for its side effects, or
   * dynamically. GitHub resolves all of them against the checked-out tree.
   */
  function localClosure(entry) {
    const closure = new Set()
    const queue = [entry]
    while (queue.length > 0) {
      const file = queue.pop()
      if (closure.has(file))
        continue
      closure.add(file)
      if (file.endsWith('/action.yaml')) {
        for (const step of actionSteps(file)) {
          const uses = String(step.uses ?? '')
          if (uses.startsWith('./'))
            queue.push(`${uses.slice(2)}/action.yaml`)
          for (const match of String(step.run ?? '').matchAll(/\b(?:node|bun)\s+(scripts\/[\w./-]+\.mjs)/g))
            queue.push(match[1])
        }
        continue
      }
      for (const match of raw(file).matchAll(/(?:\bfrom|\bimport)\s*(?:\(\s*)?'(\.{1,2}\/[^']+)'/g))
        queue.push(posix.join(posix.dirname(file), match[1]))
    }
    return closure
  }

  it('runs NOTICE again when a file that its setup reaches changes', () => {
    // The walk ignores each step's `if:`, so a file that runs only under a
    // condition, such as the resource monitor, also starts NOTICE.
    const reached = localClosure('.github/actions/setup-build/action.yaml')
    expect(reached).toContain('.github/actions/setup-cli-tools/action.yaml')
    expect(reached).toContain('scripts/download-cli-tools.mjs')
    expect(reached).toContain('scripts/http-retry.mjs')
    for (const file of reached)
      expect(needsNotice([file]), file).toBe(true)
    // A data file that a reached script reads is invisible to the walk.
    expect(needsNotice(['scripts/cli-tools.sha256'])).toBe(true)
  })

  it('follows every import form in the local closure', () => {
    const imports = /(?:\bfrom|\bimport)\s*(?:\(\s*)?'(\.{1,2}\/[^']+)'/g
    const sample = 'import { a } from \'./a.mjs\'\nimport \'./b.mjs\'\nconst c = await import(\'../c.mjs\')\nimport fs from \'node:fs\'\n'
    expect([
      ...sample.matchAll(imports),
    ].map(match => match[1])).toEqual(['./a.mjs', './b.mjs', '../c.mjs'])
  })

  it('pins every remote action to a full commit SHA with a version comment', () => {
    const pin = /^\s*(?:-\s*)?uses:\s*[\w.-]+\/[\w./-]+@[0-9a-f]{40}\s+#\s*\S+\s*$/
    const violations = []
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      for (const line of raw(file).split('\n')) {
        const match = line.match(/^\s*(?:-\s*)?uses:\s*(\S+)/)
        if (!match)
          continue
        if (line.trimStart().startsWith('#'))
          continue
        if (match[1].startsWith('./') || match[1].startsWith('/'))
          continue
        if (!pin.test(line))
          violations.push(`${file}: ${line.trim()}`)
      }
    }
    expect(violations).toEqual([])
  })

  it('covers each workflow and composite action with Renovate', () => {
    const config = JSON.parse(raw('renovate.json'))
    const patterns = config['github-actions'].managerFilePatterns.map(pattern => new RegExp(pattern.slice(1, -1)))
    expect(config.enabledManagers).toContain('github-actions')
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ])
      expect(patterns.some(pattern => pattern.test(file)), file).toBe(true)
  })

  it('excludes an inherited obsolete dependency from the prepared archive', async () => {
    // The configured archive-preparation path. The save action must own it:
    // preparation runs before the pinned save and decides what the archive holds.
    const saveAction = '.github/actions/save-cache-snapshot/action.yaml'
    expect(existsSync(resolve(root, saveAction)), `The archive preparation action is absent: ${saveAction}`).toBe(true)
    const steps = actionSteps(saveAction)
    const prepare = steps.find(step => step.id === 'prepare')
    const save = steps.find(step => step.id === 'save')
    expect(prepare, 'The save action has no archive preparation step').toBeDefined()
    expect(save, 'The save action has no archive save step').toBeDefined()
    expect(steps.indexOf(save)).toBeGreaterThan(steps.indexOf(prepare))
    expect(save.if).toBe('steps.prepare.outputs.result == \'ready\'')
    const script = String(prepare.run ?? '').match(/(scripts\/[\w-]+\.mjs)/)?.[1]
    expect(script, 'The preparation step does not run a project script').toBeDefined()
    const { prepareCacheSnapshot, activateCacheSnapshot, cleanupSnapshotStaging } = await import(`../${script}`)
    const { rootPayloadPath } = await import('./cache-policy.mjs')

    // A writer missed its exact key, so activation created an empty payload.
    // The restored active directory still holds an obsolete module beside the
    // current one, and the population writes only the current module into the
    // isolated payload. The recorded operations show which steps ran.
    const dir = fixture()
    const operations = []
    const active = join(dir, 'gomod-active')
    const moduleEnv = {
      ...inheritedEnvironment(),
      RUNNER_OS: 'Linux',
      RUNNER_ARCH: 'X64',
      GOMODCACHE: active,
    }
    const moduleDir = name => join(active, 'cache', 'download', name, '@v')
    mkdirSync(moduleDir('obsolete.mod'), { recursive: true })
    writeFileSync(join(moduleDir('obsolete.mod'), 'v1.0.0.info'), 'obsolete\n')
    mkdirSync(moduleDir('current.mod'), { recursive: true })
    writeFileSync(join(moduleDir('current.mod'), 'v2.0.0.info'), 'current\n')
    const activation = await activateCacheSnapshot({
      kind: 'go-modules',
      key: `go-modules-3-Linux-${'a'.repeat(64)}`,
      writer: true,
      workspace: root,
      env: moduleEnv,
      log: message => operations.push(`activate: ${message}`),
    })
    expect(activation.outcome).toBe('writer-empty')
    const payloadRoot = rootPayloadPath('go-modules', 'gomod', moduleEnv, root)
    operations.push('populate: go mod download into the isolated payload root')
    // The population points GOMODCACHE at the payload root of the gomod
    // active root, so the download tree grows inside it.
    mkdirSync(join(payloadRoot, 'cache', 'download', 'current.mod', '@v', 'v2.0.0'), { recursive: true })
    writeFileSync(join(payloadRoot, 'cache', 'download', 'current.mod', '@v', 'v2.0.0', 'v2.0.0.info'), 'current\n')
    const prepared = await prepareCacheSnapshot({
      kind: 'go-modules',
      key: `go-modules-3-Linux-${'a'.repeat(64)}`,
      workspace: root,
      env: moduleEnv,
      log: message => operations.push(`prepare: ${message}`),
    })
    expect(prepared.result).toBe('ready')
    expect(operations.some(entry => entry.startsWith('populate: '))).toBe(true)
    const archive = readdirSync(join(prepared.archivePath, 'gomod', 'cache', 'download'), { recursive: true })
      .map(entry => entry.split(join.sep).join('/'))
    expect(archive.some(entry => entry.includes('obsolete.mod'))).toBe(false)
    expect(archive.some(entry => entry.includes('current.mod'))).toBe(true)
    await cleanupSnapshotStaging({ kind: 'go-modules', workspace: root })
    expect(existsSync(join(root, '.tmp', 'ci-cache', 'snapshots', 'go-modules'))).toBe(false)
  })

  it('prevents the save when archive preparation fails', async () => {
    const saveAction = '.github/actions/save-cache-snapshot/action.yaml'
    expect(existsSync(resolve(root, saveAction)), `The archive preparation action is absent: ${saveAction}`).toBe(true)
    const steps = actionSteps(saveAction)
    const prepare = steps.find(step => step.id === 'prepare')
    const save = steps.find(step => step.id === 'save')
    const cleanup = steps.find(step => step.id === 'cleanup')
    expect(prepare, 'The save action has no archive preparation step').toBeDefined()
    expect(save, 'The save action has no archive save step').toBeDefined()
    expect(cleanup, 'The save action has no staging cleanup step').toBeDefined()
    // Preparation failure must fail its step: no continue-on-error, no always().
    expect(prepare['continue-on-error'] ?? false).toBe(false)
    expect(prepare.if).toBeUndefined()
    expect(save.if).toBe('steps.prepare.outputs.result == \'ready\'')
    expect(cleanup.if).toBe('always()')
    const script = String(prepare.run ?? '').match(/(scripts\/[\w-]+\.mjs)/)?.[1]
    expect(script, 'The preparation step does not run a project script').toBeDefined()
    const { prepareCacheSnapshot, cleanupSnapshotStaging } = await import(`../${script}`)

    // The fixture records which operations actually execute. A native Go
    // writer whose required build-output root is absent must fail
    // preparation, so the conditional save never runs and the staging
    // payload is removed.
    const dir = fixture()
    const operations = []
    const executed = { prepare: 0, save: 0, cleanup: 0 }
    const gocache = join(dir, 'go-build-absent')
    let prepareOutcome
    try {
      executed.prepare++
      const prepared = await prepareCacheSnapshot({
        kind: 'native-go',
        key: `go-build-3-Linux-X64-ubuntu24-go1.27.1-${'a'.repeat(64)}-2027-W01`,
        workspace: root,
        env: {
          ...inheritedEnvironment(),
          RUNNER_OS: 'Linux',
          RUNNER_ARCH: 'X64',
          CACHE_IMAGE: 'ubuntu24',
          GOLANG_VERSION: '1.27.1',
          GITHUB_REF: 'refs/heads/main',
          GITHUB_EVENT_NAME: 'push',
          GOCACHE: gocache,
          GOLANGCI_LINT_CACHE: '',
        },
        log: message => operations.push(`prepare: ${message}`),
      })
      prepareOutcome = prepared
    }
    catch (error) {
      prepareOutcome = { failed: error.message.split('\n')[0] }
    }
    expect(prepareOutcome.failed, `Preparation unexpectedly succeeded: ${JSON.stringify(prepareOutcome)}`).toBeString()
    // The action runs its save only on a ready preparation result.
    if (prepareOutcome.result === 'ready')
      executed.save++
    await cleanupSnapshotStaging({ kind: 'native-go', workspace: root })
    executed.cleanup++
    expect(executed).toEqual({ prepare: 1, save: 0, cleanup: 1 })
    expect(existsSync(join(root, '.tmp', 'ci-cache', 'snapshots', 'native-go'))).toBe(false)
  })
})

describe('renovate workflow and protection', () => {
  it('requires the proposed Hugo and Hextra site to build on Linux amd64', () => {
    const linux = yaml('.github/workflows/ci.yaml').jobs.linux
    const site = linux.steps.find(step => step.run === 'task site')
    expect(site).toBeDefined()
    expect(site.if).toBe('matrix.role == \'build\'')
    expect(site['continue-on-error']).toBeUndefined()
    const checkout = linux.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(checkout.with['fetch-depth']).toBe(expression('matrix.role == \'build\' && \'0\' || \'1\''))
    const noticeCheckout = yaml('.github/workflows/notice.yaml').jobs.check.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(noticeCheckout.with['fetch-depth']).toBe(1)
    expect(noticeCheckout.with['fetch-tags']).toBe(false)
  })
  it('excludes installed JavaScript dependencies from every Docker context location', () => {
    const patterns = raw('.dockerignore').split('\n').filter(line => line.includes('node_modules')).map(line => `${line.replace(/\/$/, '')}/**`)
    for (const file of ['frontend/node_modules/bun/package.json', '.github/renovate/node_modules/renovate/package.json', 'tools/nested/node_modules/package/index.js'])
      expect(patterns.some(pattern => new Bun.Glob(pattern).match(file)), file).toBe(true)
  })
  it('excludes the Computer Use companion from the Docker context, and keeps the Worker package of the same name', () => {
    // Docker matches a pattern from the root of the context, and a matched directory excludes everything below it.
    const patterns = raw('.dockerignore').split('\n').map(line => line.trim().replace(/\/$/, '')).filter(line => line && !line.startsWith('#') && !line.startsWith('!'))
    const excluded = file => patterns.some(pattern => new Bun.Glob(pattern).match(file) || new Bun.Glob(`${pattern}/**`).match(file))
    for (const file of ['computer/rust/target/release/leapmux-computer-use', 'computer/rust/src/main.rs', 'leapmux-computer-use', 'leapmux-computer-use.exe'])
      expect(excluded(file), file).toBe(true)
    for (const file of ['backend/internal/worker/computer/manager.go', 'frontend/src/components/computer/ComputerPane.tsx', 'proto/leapmux/v1/computer.proto'])
      expect(excluded(file), file).toBe(false)
  })
  it('installs and validates before it creates installation tokens', () => {
    const workflow = yaml('.github/workflows/renovate.yaml')
    const steps = workflow.jobs.renovate.steps
    const position = name => steps.findIndex(step => step.name === name)
    expect(workflow.permissions).toEqual({ contents: 'read' })
    expect(workflow.jobs.renovate.env.LOG_FORMAT).toBe('json')
    expect(workflow.concurrency).toEqual({ 'group': 'renovate', 'cancel-in-progress': false, 'queue': 'max' })
    expect(workflow.on.workflow_dispatch.inputs.mode.default).toBe('dry-run')
    expect(workflow.jobs.renovate.if).toContain('github.repository == \'leapmux/leapmux\'')
    for (const name of [
      'Install pinned Renovate without scripts',
      'Validate configuration',
      'Compile trusted import helper',
      'Validate Renovate renderers',
    ])
      expect(position(name)).toBeLessThan(position('Create read-only installation token'))
    expect(position('Prepare active security alerts')).toBeLessThan(position('Create publishing installation token'))
    expect(steps.find(step => step.uses === './.github/actions/setup-build').with['setup-desktop']).toBe('false')
    const read = steps.find(step => step.id === 'read')
    const write = steps.find(step => step.id === 'write')
    for (const [key, value] of Object.entries(read.with)) {
      if (key.startsWith('permission-'))
        expect(value).toBe('read')
    }
    expect(write.with['permission-administration']).toBe('read')
    expect(write.with['permission-workflows']).toBe('write')
    for (const step of [read, write]) {
      expect(step.with['client-id']).toBe(expression('vars.RENOVATE_APP_CLIENT_ID'))
      expect(step.with['app-id']).toBeUndefined()
      expect(step.with.owner).toBe('leapmux')
      expect(step.with.repositories).toBe('leapmux')
      expect(step.with['permission-organization-members']).toBeUndefined()
      expect(step.with['permission-merge-queues']).toBeUndefined()
    }
    const dry = steps.find(step => step.name === 'Run read-only dry run')
    expect(dry['timeout-minutes']).toBe(50)
    expect(steps.find(step => step.name === 'Publish dependency updates')['timeout-minutes']).toBe(50)
    expect(dry.env.RENOVATE_TOKEN).toBe(expression('steps.read.outputs.token'))
    expect(dry.run).toBe('task renovate-dry-run')
    const tasks = yaml('Taskfile.yaml').tasks
    const dryEnvironment = tasks['renovate-dry-run'].env
    expect(dryEnvironment.RENOVATE_DRY_RUN).toBe('full')
    expect(dryEnvironment.RENOVATE_FORCE).toBeUndefined()
    // A local run has no workflow environment, so both targets supply these themselves.
    for (const target of ['renovate', 'renovate-dry-run']) {
      expect(tasks[target].env.RENOVATE_TRUSTED_ROOT, target).toBe('{{.ROOT_DIR}}')
      expect(tasks[target].env.LOG_LEVEL, target).toBe('debug')
    }
    const rebase = steps.find(step => step.name === 'Measure representative rebases')
    expect(rebase.if).toBe(dry.if)
    expect(rebase.run).toBe('task renovate-rebase-benchmark')
    expect(rebase['timeout-minutes']).toBe(10)
    expect(rebase.env?.RENOVATE_TOKEN).toBeUndefined()
    expect(rebase.env?.GH_TOKEN).toBeUndefined()
    expect(read.with['permission-vulnerability-alerts']).toBe('read')
    const comments = steps.find(step => step.name === 'Publish PR detail comments')
    expect(position(comments.name)).toBeGreaterThan(position('Publish dependency updates'))
    expect(comments.if).toContain('steps.write.outcome == \'success\'')
    expect(comments.if).toContain('!cancelled()')
    expect(comments.env.GH_TOKEN).toBe(expression('steps.write.outputs.token'))
    expect(comments.run).toBe('task publish-renovate-details')
    const renderer = steps.find(step => step.name === 'Validate Renovate renderers')
    expect(renderer.run).toBe('node scripts/run-test-suite.mjs renovate-renderers task test-scripts -- ./scripts/renovate-pr-details.test.mjs ./scripts/renovate-dashboard.test.mjs')
    const reports = steps.find(step => step.uses === './.github/actions/upload-test-results')
    expect(reports.if).toBe('always()')
    expect(steps.indexOf(reports)).toBeGreaterThan(steps.indexOf(renderer))
    expect(renderer.env?.GH_TOKEN).toBeUndefined()
    expect(steps.some(step => step.name === 'Validate PR detail comments')).toBe(false)
    const diagnostics = steps.find(step => step.name === 'Upload timing and diagnostic records')
    expect(diagnostics.if).toBe('always()')
    expect(diagnostics.with.path.split('\n')).toContain('.tmp/renovate-shims/invocations.jsonl')
  })
  it('publishes without depending on GitHub branch protection or a snapshot', () => {
    const steps = yaml('.github/workflows/renovate.yaml').jobs.renovate.steps
    expect(steps.some(step => step.run?.includes('check-renovate-protection'))).toBe(false)
    expect(steps.some(step => step.env?.RENOVATE_PROTECTION_SNAPSHOT)).toBe(false)
  })
  it('rejects publishing before activation and rejects every ref except upstream main', () => {
    const step = yaml('.github/workflows/renovate.yaml').jobs.renovate.steps[0]
    for (const [repository, ref, mode, ready, expected] of [
      [
        'leapmux/leapmux',
        'refs/heads/main',
        'dry-run',
        'false',
        true,
      ],
      [
        'leapmux/leapmux',
        'refs/heads/main',
        'publish',
        'false',
        false,
      ],
      [
        'leapmux/leapmux',
        'refs/heads/main',
        'publish',
        'true',
        true,
      ],
      [
        'fork/leapmux',
        'refs/heads/main',
        'dry-run',
        'true',
        false,
      ],
      [
        'leapmux/leapmux',
        'refs/heads/Main',
        'dry-run',
        'true',
        false,
      ],
      [
        'leapmux/leapmux',
        'refs/tags/main',
        'publish',
        'true',
        false,
      ],
      [
        'leapmux/leapmux',
        'refs/heads/main',
        'invalid',
        'true',
        false,
      ],
    ]) {
      const result = runShell(step.run, fixture(), {
        GITHUB_REPOSITORY: repository,
        GITHUB_REF: ref,
        MODE: mode,
        PUBLISH_READY: ready,
      })
      expect(result.status === 0).toBe(expected)
    }
  })
  it('checks the release age of every pull request and passes a push in seconds', () => {
    const ci = yaml('.github/workflows/ci.yaml')
    expect(Object.keys(ci.on).sort()).toEqual(['pull_request', 'push'])
    const job = ci.jobs['dependency-age']
    expect(job['runs-on']).toBe('ubuntu-24.04')
    // A security branch reads the open Dependabot alerts with the job token.
    expect(job.permissions).toEqual({ 'contents': 'read', 'vulnerability-alerts': 'read' })
    const [scope, ...rest] = job.steps
    expect(scope.id).toBe('scope')
    expect(scope.env.PULL_REQUEST).toBe(expression('github.event_name == \'pull_request\''))
    for (const step of rest)
      expect(step.if, step.name ?? step.uses).toBe('steps.scope.outputs.checked == \'true\'')
    for (const [event, expected] of [
      ['true', 'checked=true'],
      ['false', 'checked=false'],
    ]) {
      const directory = fixture()
      expect(runShell(scope.run, directory, { PULL_REQUEST: event }).status).toBe(0)
      expect(readFileSync(join(directory, 'output'), 'utf8').trim()).toBe(expected)
    }
    const checkout = rest.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(checkout.with).toEqual({ 'fetch-depth': 2, 'persist-credentials': false })
    // The check needs no compiled cache and no dependency download.
    expect(rest.some(step => step.uses === './.github/actions/setup-build')).toBe(false)
    expect(rest.map(step => String(step.uses ?? '').split('@')[0]).filter(Boolean)).toEqual([
      'actions/checkout',
      './.github/actions/load-versions',
      'actions/setup-go',
      'oven-sh/setup-bun',
      'actions/setup-node',
      './.github/actions/setup-cli-tools',
    ])
    // The check runs `task`, so the tool step must install it.
    expect(canonicalToolNames(rest.find(step => step.uses === './.github/actions/setup-cli-tools').with.tools)).toContain('task')
    expect(rest.find(step => String(step.uses).startsWith('actions/setup-go@')).with.cache).toBe(false)
    // The pins come from the base commit: the job checks it out before it
    // loads a version. The workspace then returns to the merge commit before
    // the installer step starts, so the installer resolves against one commit.
    const names = rest.map(step => step.name ?? step.uses)
    const checkoutBase = names.indexOf('Check out the base commit')
    const loadVersions = names.indexOf('Load tool versions')
    const returnToMerge = names.indexOf('Return to the merge commit and keep the base in a worktree')
    const installTask = rest.findIndex(step => step.uses === './.github/actions/setup-cli-tools')
    expect(checkoutBase).toBeGreaterThanOrEqual(0)
    expect(loadVersions).toBeGreaterThan(checkoutBase)
    expect(returnToMerge).toBeGreaterThan(loadVersions)
    expect(installTask).toBeGreaterThan(returnToMerge)
    const check = rest.at(-1)
    // The judge, its Taskfile, and the Renovate tree run from the base worktree.
    expect(check.run).toBe('task -d "$BASE_CHECKOUT" check-dependency-age -- --base HEAD --head "$PR_MERGE_SHA" --head-ref "$HEAD_REF"')
    expect(check.env).toEqual({
      HEAD_REF: expression('github.head_ref'),
      GITHUB_TOKEN: expression('secrets.GITHUB_TOKEN'),
    })
    expect(yaml('Taskfile.yaml').tasks['check-dependency-age']).toEqual({
      desc: 'Reject a pull request whose lockfiles add a version younger than the minimum release age',
      deps: ['install-renovate-packages'],
      cmds: ['bun scripts/check-dependency-age.mjs {{.CLI_ARGS}}'],
    })
  })
  /**
   * Commit `baseFiles` on main in `directory`, commit `headFiles` on the
   * branch renovate/x, and merge that branch into main with a merge commit,
   * as GitHub does for a pull request. Return the base and merge commits.
   */
  function mergedPullRequest(directory, { baseFiles, headFiles }) {
    const base = gitRepository(directory, { files: baseFiles })
    git(directory, ['checkout', '-q', '-b', 'renovate/x'])
    writeFiles(directory, headFiles)
    git(directory, ['add', '--all'])
    git(directory, ['commit', '-q', '-m', 'head'])
    git(directory, ['checkout', '-q', 'main'])
    git(directory, [
      'merge',
      '-q',
      '--no-ff',
      '-m',
      'merge',
      'renovate/x',
    ])
    return {
      base,
      merge: git(directory, ['rev-parse', 'HEAD']),
    }
  }
  it('checks out the base commit and records the merge commit for the age check', () => {
    const step = yaml('.github/workflows/ci.yaml').jobs['dependency-age'].steps.find(entry => entry.name === 'Check out the base commit')
    const directory = fixture()
    const { base, merge } = mergedPullRequest(directory, {
      baseFiles: { file: 'base\n' },
      headFiles: { file: 'head\n' },
    })
    const result = runShell(step.run, directory)
    expect(result.status, result.stderr).toBe(0)
    expect(git(directory, ['rev-parse', 'HEAD'])).toBe(base)
    expect(outputFile(directory, 'environment').trim()).toBe(`PR_MERGE_SHA=${merge}`)
  })
  it('returns the workspace to the merge commit and keeps the base in a worktree', () => {
    const steps = yaml('.github/workflows/ci.yaml').jobs['dependency-age'].steps
    const checkoutBase = steps.find(entry => entry.name === 'Check out the base commit')
    const returnToMerge = steps.find(entry => entry.name === 'Return to the merge commit and keep the base in a worktree')
    const directory = fixture()
    const runnerTemp = fixture()
    const { base, merge } = mergedPullRequest(directory, {
      baseFiles: { 'versions.env': 'TASK_VERSION=1.0.0\n', 'scripts/judge.mjs': 'base judge\n' },
      headFiles: { 'versions.env': 'TASK_VERSION=9.0.0\n', 'scripts/judge.mjs': 'merge judge\n' },
    })
    const first = runShell(checkoutBase.run, directory)
    expect(first.status, first.stderr).toBe(0)
    // Load tool versions runs here and reads the base pins.
    expect(readFileSync(join(directory, 'versions.env'), 'utf8')).toBe('TASK_VERSION=1.0.0\n')
    const second = runShell(returnToMerge.run, directory, { PR_MERGE_SHA: merge, RUNNER_TEMP: runnerTemp })
    expect(second.status, second.stderr).toBe(0)
    const baseCheckout = join(runnerTemp, 'base')
    // The workspace holds the merge commit, so the installer resolves there.
    expect(git(directory, ['rev-parse', 'HEAD'])).toBe(merge)
    expect(readFileSync(join(directory, 'scripts', 'judge.mjs'), 'utf8')).toBe('merge judge\n')
    // The judge runs from the base worktree.
    expect(git(baseCheckout, ['rev-parse', 'HEAD'])).toBe(base)
    expect(readFileSync(join(baseCheckout, 'scripts', 'judge.mjs'), 'utf8')).toBe('base judge\n')
    expect(fields(outputFile(directory, 'environment'))).toEqual({
      PR_MERGE_SHA: merge,
      BASE_CHECKOUT: baseCheckout,
    })
  })
  it('keeps the administrator credential in the release environment and atomic push only', () => {
    const release = yaml('.github/workflows/release.yaml').jobs.release
    expect(release.environment).toBe('release-admin')
    const checkout = release.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(checkout.with['persist-credentials']).toBe(false)
    const readers = release.steps.filter(step => JSON.stringify(step).includes('secrets.RELEASE_ADMIN_TOKEN'))
    expect(readers.map(step => step.name)).toEqual(['Push version commits and release tag'])
    for (const step of release.steps) {
      expect(String(step.run ?? '')).not.toMatch(/(?:bun install|go tool|task |cargo )/)
    }
    for (const file of workflowFiles.filter(file => file !== '.github/workflows/release.yaml'))
      expect(raw(file)).not.toContain('RELEASE_ADMIN_TOKEN')
    expect(release.steps.find(step => step.name === 'Create GitHub Release (draft)').env.GH_TOKEN).toBe(expression('secrets.GITHUB_TOKEN'))
  })
  it('builds every published container variant and reports NOTICE on every pull request and push', () => {
    const ci = yaml('.github/workflows/ci.yaml')
    // Each OS family job builds and tests both its lean runtime and
    // runtime-browser stages sequentially on one Buildx daemon.
    expect(ci.jobs.docker.strategy.matrix.variant).toEqual(yaml('.github/workflows/publish-container.yaml').jobs.build.strategy.matrix.variant)
    expect(ci.jobs.docker.strategy.matrix.variant).toEqual([
      'alpine',
      'ubuntu',
    ])
    for (const step of ci.jobs.docker.steps.filter(step => String(step.uses).includes('docker-build') || String(step.uses).includes('build-docker-image')))
      expect(step.with.variant).toBe(expression('matrix.variant'))
    const buildImageSteps = actionSteps('.github/actions/build-docker-image/action.yaml')
    expect(buildImageSteps.find(step => step.id === 'image')?.with?.target).toBe('runtime')
    expect(buildImageSteps.find(step => step.id === 'browser-image')?.with?.target).toBe('runtime-browser')
    expect(ci.jobs.linux.steps.find(step => step.run === 'task lint').if).toBe('matrix.role == \'lint\'')
    expect(ci.jobs.linux.steps.find(step => step.run === 'task validate-site-tools').if).toBe('matrix.role == \'build\'')
    expect(ci.jobs.linux.steps.find(step => step.run === 'task renovate-extract').if).toBe('matrix.role == \'build\'')
    // Every JavaScript tool comes from a lockfile that the release-age check reads.
    expect(yaml('Taskfile.yaml').tasks['validate-site-tools']).toMatchObject({
      dir: 'site',
      cmds: [
        'bun install --frozen-lockfile --ignore-scripts',
        './node_modules/.bin/wrangler --version',
        './node_modules/.bin/pagefind --version',
        'test -f node_modules/asciinema-player/dist/bundle/asciinema-player.min.js',
        'test -f node_modules/asciinema-player/dist/bundle/asciinema-player.css',
      ],
    })
    for (const file of ['Taskfile.yaml', ...workflowFiles])
      expect(raw(file), file).not.toMatch(/\bbunx\b|wrangler-action/)
    const notice = yaml('.github/workflows/notice.yaml')
    expect(notice.on.pull_request.paths).toBeUndefined()
    expect(notice.on.push.paths).toBeUndefined()
    expect(notice.jobs.check.name).toBe('NOTICE')
    expect(notice.jobs.check.steps.find(step => step.name === 'Regenerate NOTICE').if).toBe('steps.inputs.outputs.needed == \'true\'')
  })
})

describe('cache native setup', () => {
  const setupSteps = () => actionSteps('.github/actions/setup-build/action.yaml')
  const aptPackages = 'libwebkit2gtk-4.1-dev libgtk-3-dev libayatana-appindicator3-dev librsvg2-dev libssl-dev libsoup-3.0-dev xdg-utils libgstreamer1.0-dev libgstreamer-plugins-base1.0-dev libgstreamer-plugins-bad1.0-dev gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad gstreamer1.0-plugins-ugly gstreamer1.0-libav gstreamer1.0-tools gstreamer1.0-x gstreamer1.0-alsa gstreamer1.0-gl gstreamer1.0-gtk3 gstreamer1.0-pulseaudio'

  it('restores the compiled caches in the setup and saves them only after the validation of their outputs', () => {
    const steps = setupSteps()
    const goBuild = steps.find(step => step.id === 'go-build')
    const goRestore = steps.find(step => step.id === 'go-restore')
    const rustBuild = steps.find(step => step.id === 'rust-build')
    const rustRestore = steps.find(step => step.id === 'rust-restore')
    expect(goRestore.with).toEqual({
      'kind': 'native-go',
      'key': expression('steps.go-build.outputs.key'),
      'restore-keys': expression('inputs.save-build-caches != \'true\' && steps.go-build.outputs.restore-prefix || \'\''),
      'writer': expression('inputs.save-build-caches'),
    })
    expect(rustRestore.with).toEqual({
      'kind': 'native-rust',
      'key': expression('steps.rust-build.outputs.key'),
      'restore-keys': expression('inputs.save-build-caches != \'true\' && steps.rust-build.outputs.restore-prefix || \'\''),
      'writer': expression('inputs.save-build-caches'),
    })
    expect(steps.indexOf(goBuild)).toBeLessThan(steps.indexOf(goRestore))
    expect(steps.indexOf(rustBuild)).toBeLessThan(steps.indexOf(rustRestore))
    for (const name of ['linux', 'macos', 'windows']) {
      const job = yaml('.github/workflows/ci.yaml').jobs[name]
      const saveSteps = job.steps.filter(step => step.uses === './.github/actions/save-cache-snapshot')
      const goSave = job.steps.find(step => step.id === 'go-cache-save')
      const rustSave = saveSteps.find(step => step.with.kind === 'native-rust')
      const prune = job.steps.find(step => step.uses === './.github/actions/prune-build-cache')
      expect(goSave.with).toEqual({
        kind: 'native-go',
        key: expression('steps.setup.outputs.cache-key'),
      })
      expect(goSave.if).toBe('github.ref == \'refs/heads/main\' && steps.setup.outputs.go-save-required == \'true\'')
      expect(rustSave.with).toEqual({
        kind: 'native-rust',
        key: expression('steps.setup.outputs.rust-cache-key'),
      })
      expect(rustSave.if).toBe('github.ref == \'refs/heads/main\' && steps.setup.outputs.rust-save-required == \'true\'')
      // The pruner follows the Go save and a capacity skip cannot request it.
      expect(prune.if).toBe('github.ref == \'refs/heads/main\' && steps.go-cache-save.outputs.result == \'ready\'')
      expect(job.steps.indexOf(prune)).toBeGreaterThan(job.steps.indexOf(goSave))
      const indexOfRun = pattern => job.steps.findLastIndex(step => pattern.test(step.run ?? ''))
      if (name === 'macos') {
        // A cold run can reach the time limit of the job. So each save follows the last step that compiles or needs its
        // outputs, and the next run starts warm.
        expect(job.steps.indexOf(goSave)).toBeGreaterThan(indexOfRun(/\btask test-native-desktop$/))
        expect(job.steps.indexOf(goSave)).toBeLessThan(indexOfRun(/^task build$/))
        expect(job.steps.indexOf(rustSave)).toBeGreaterThan(indexOfRun(/^task check-build-cache$/))
        expect(job.steps.indexOf(rustSave)).toBeLessThan(indexOfRun(/native-cli-ci\.mjs$/))
        continue
      }
      // The other saves run at the end of the job, after every validation step.
      const lastValidation = indexOfRun(/\btask (?:test(?:-ci)?|test-native(?:-core|-desktop|-linux)?|build|check-build-cache|lint(?:-native-linux)?)$|node scripts\/native-cli-ci\.mjs$/)
      expect(job.steps.indexOf(goSave)).toBeGreaterThan(lastValidation)
      expect(job.steps.indexOf(rustSave)).toBeGreaterThan(lastValidation)
    }
    // The Rust save trims desktop/rust/target in place. The macOS service check then builds the desktop app again when an
    // output of its build is in there.
    const outputs = yaml('Taskfile.yaml').tasks['build-desktop-darwin'].vars.OUTPUTS
    expect(outputs.length).toBeGreaterThan(0)
    expect(outputs.filter(output => output.startsWith('desktop/rust/target'))).toEqual([])
    // The artifact jobs stay readers: they save no compiled cache and pass no writer input.
    const desktop = yaml('.github/workflows/desktop-artifacts.yaml')
    for (const job of Object.values(desktop.jobs)) {
      for (const step of job.steps ?? []) {
        expect(['native-go', 'native-rust']).not.toContain(step.with?.kind)
        expect(step.with?.['save-build-caches']).toBeUndefined()
      }
    }
    // Only main CI platform jobs may enable compiled-cache saves. Other jobs may explicitly disable them.
    const savers = []
    for (const file of workflowFiles) {
      for (const { jobName, step } of jobSteps(yaml(file))) {
        if (step.uses !== './.github/actions/setup-build')
          continue
        if (step.with?.['save-build-caches'] !== undefined && step.with['save-build-caches'] !== 'false')
          savers.push(`${file}:${jobName}`)
      }
    }
    expect(savers.sort()).toEqual([
      '.github/workflows/ci.yaml:linux',
      '.github/workflows/ci.yaml:macos',
      '.github/workflows/ci.yaml:windows',
    ])
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ])
      expect(raw(file)).not.toContain('rust-save-if')
  })

  it('separates the Rust download snapshot from the compiled snapshot and keeps one debug level', () => {
    const steps = setupSteps()
    const setting = steps.find(step => step.name === 'Set the Cargo debug information level')
    const rustRestore = steps.findIndex(step => step.id === 'rust-restore')
    const cargoDownloads = steps.findIndex(step => step.uses === './.github/actions/dependency-caches' && step.with.cargo === 'true')
    const removeAmbient = steps.findIndex(step => step.name === 'Remove ambient Rust toolchains')
    // The compiled restore needs the debug level, the trimmed compiler
    // fingerprints need one toolchain, and the registry fill runs after the
    // compiled restore so a fallback hit from an older lockfile still gets
    // the current index and cache.
    expect(steps.indexOf(setting)).toBeLessThan(rustRestore)
    expect(removeAmbient).toBeGreaterThan(0)
    expect(removeAmbient).toBeLessThan(rustRestore)
    expect(cargoDownloads).toBeGreaterThan(rustRestore)
    const dir = fixture()
    expect(runShell(setting.run, dir).status).toBe(0)
    expect(outputFile(dir, 'environment')).toBe('CARGO_PROFILE_DEV_DEBUG=line-tables-only\n')
    for (const file of ['ci.yaml', 'desktop-artifacts.yaml'])
      expect(yaml(`.github/workflows/${file}`).env?.CARGO_PROFILE_DEV_DEBUG).toBeUndefined()
    // The compiled Rust key carries no weekly epoch; the trimming rule
    // bounds its growth.
    expect(String(rustBuildKey())).not.toContain('CACHE_WEEK')
    function rustBuildKey() {
      const build = setupSteps().find(step => step.id === 'rust-build')
      return build.run
    }
  })

  it('restores, trims, and saves the APT snapshot around the prerequisite installation', () => {
    const steps = setupSteps()
    const index = name => steps.findIndex(step => step.name === name || step.id === name)
    const prepare = index('Prepare the APT package cache')
    const restore = index('Restore the APT package snapshot')
    const source = index('Configure the Nushell APT repository')
    const update = index('Update APT package indexes')
    const install = index('Install Tauri system dependencies')
    const installShells = index('Install Linux test shells')
    const save = steps.findIndex(step => step.name === 'Save the APT package snapshot')
    expect(restore).toBeGreaterThan(prepare)
    expect(install).toBeGreaterThan(restore)
    expect(source).toBeGreaterThan(restore)
    expect(update).toBeGreaterThan(source)
    expect(install).toBeGreaterThan(update)
    expect(save).toBeGreaterThan(install)
    expect(installShells).toBeGreaterThan(update)
    expect(save).toBeGreaterThan(installShells)
    expect(steps[save].uses).toBe('./.github/actions/save-cache-snapshot')
    expect(steps[save].if).toContain('steps.apt-restore.outputs.save-required == \'true\'')
    expect(steps[save].with.key).toBe(expression('steps.apt-restore.outputs.cache-key'))
    for (const pkg of aptPackages.split(' ')) expect(steps[install].run).toContain(pkg)
  })

  it('limits APT downloads and installs only after successful downloads', () => {
    const dir = fixture()
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    const sudo = join(bin, 'sudo')
    writeFileSync(sudo, `#!/bin/sh
printf '%s\\n' "$*"
if [ "$1" = timeout ]; then exit "$APT_FETCH_STATUS"; fi
`)
    chmodSync(sudo, 0o755)
    const env = {
      CI_APT_HELPER: join(root, 'scripts', 'ci-apt.sh'),
      APT_FETCH_STATUS: '0',
    }
    const apt = 'apt-get -o Acquire::Retries=2 -o Acquire::http::Timeout=15 -o Acquire::https::Timeout=15'
    const update = runShell('bash "$CI_APT_HELPER" update', dir, env, bin)
    expect(update.status, update.stderr).toBe(0)
    expect(update.stdout).toBe(`timeout --kill-after=15s 3m ${apt} update --error-on=any\n`)
    const script = 'bash "$CI_APT_HELPER" install fish nushell'
    const download = `timeout --kill-after=15s 10m ${apt} install --download-only -y --no-install-recommends fish nushell\n`
    const installed = runShell(script, dir, env, bin)
    expect(installed.status, installed.stderr).toBe(0)
    expect(installed.stdout).toBe(`${download}apt-get install --no-download -y --no-install-recommends fish nushell\n`)
    const timedOut = runShell(script, dir, { ...env, APT_FETCH_STATUS: '124' }, bin)
    expect(timedOut.status).toBe(124)
    expect(timedOut.stdout).toBe(download)

    expect(raw('.github/workflows/ci.yaml')).not.toContain('apt-mirrors.txt')
  })

  it('installs shells only for the native tests and caches Homebrew downloads', () => {
    const setup = yaml('.github/actions/setup-build/action.yaml')
    expect(setup.inputs['test-shells'].default).toBe('false')
    const enabledJobs = []
    for (const file of workflowFiles) {
      for (const { jobName, step } of jobSteps(yaml(file))) {
        if (step.uses === './.github/actions/setup-build' && step.with?.['test-shells'] === 'true')
          enabledJobs.push(`${file}:${jobName}`)
      }
    }
    expect(enabledJobs.sort()).toEqual([
      '.github/workflows/ci.yaml:linux',
      '.github/workflows/ci.yaml:macos',
      '.github/workflows/ci.yaml:windows',
    ])

    const steps = setup.runs.steps
    const locate = steps.find(step => step.name === 'Locate the Homebrew download cache')
    const restore = steps.find(step => step.id === 'homebrew-restore')
    const install = steps.find(step => step.name === 'Install macOS test shells')
    const save = steps.find(step => step.name === 'Save the Homebrew download snapshot')
    const required = steps.find(step => step.name === 'Require the native test shells')
    const condition = 'runner.os == \'macOS\' && inputs.test-shells == \'true\''
    for (const step of [locate, restore, install]) expect(step.if).toBe(condition)
    expect(save.if).toBe(`${condition} && steps.homebrew-restore.outputs.save-required == 'true'`)
    let priorIndex = -1
    for (const step of [
      locate,
      restore,
      install,
      save,
      required,
    ]) {
      const index = steps.indexOf(step)
      expect(index).toBeGreaterThan(priorIndex)
      priorIndex = index
    }
    expect(restore.with).toEqual({
      kind: 'homebrew-downloads',
      key: expression('steps.tool-keys.outputs.homebrew'),
      writer: 'true',
    })
    expect(save.with).toEqual({
      kind: 'homebrew-downloads',
      key: expression('steps.homebrew-restore.outputs.cache-key'),
    })
    const dir = fixture()
    const located = runShell(locate.run, dir, { RUNNER_TEMP: dir })
    expect(located.status, located.stderr).toBe(0)
    const brewCache = fields(outputFile(dir, 'environment')).HOMEBREW_CACHE
    expect(existsSync(join(brewCache, 'downloads'))).toBe(true)

    for (const [os, shells] of [
      ['Linux', 'bash,zsh,sh,ash,dash,ksh,fish,csh,tcsh,nu,elvish,xonsh,pwsh'],
      ['macOS', 'bash,zsh,sh,dash,ksh,fish,csh,tcsh,nu,elvish,xonsh,pwsh'],
      ['Windows', 'powershell,pwsh,git-bash'],
    ]) {
      const dir = fixture()
      const result = runShell(required.run, dir, { RUNNER_OS: os })
      expect(result.status, result.stderr).toBe(0)
      expect(fields(outputFile(dir, 'environment')).LEAPMUX_REQUIRE_PROFILE_SHELLS).toBe(shells)
    }
  })

  it('saves the Tauri, spinner, and pricing catalog snapshots after a complete packaging build', () => {
    // The setup restores these tool caches as a writer without a fallback.
    const steps = setupSteps()
    const tauri = steps.find(step => step.id === 'tauri-restore')
    const spinners = steps.find(step => step.id === 'spinners-restore')
    const pricing = steps.find(step => step.id === 'model-catalog-restore')
    expect(tauri.with.writer).toBe('true')
    expect(tauri.with['restore-keys']).toBeUndefined()
    expect(spinners.with.writer).toBe('true')
    expect(spinners.with['restore-keys']).toBeUndefined()
    expect(pricing.with.writer).toBe('true')
    expect(pricing.with['restore-keys']).toBeUndefined()
    // Every job that completes a packaging build publishes the tool caches;
    // none of them saves compiled caches.
    for (const file of ['.github/workflows/ci.yaml', '.github/workflows/desktop-artifacts.yaml']) {
      const document = yaml(file)
      for (const [jobName, job] of Object.entries(document.jobs)) {
        const stepsWithBuild = (job.steps ?? []).some(step => step.run === 'task build')
        if (!stepsWithBuild)
          continue
        const tauriSave = (job.steps ?? []).find(step => step.name === 'Save the Tauri tool snapshot')
        const spinnerSave = (job.steps ?? []).find(step => step.name === 'Save the spinner source snapshot')
        const pricingSave = (job.steps ?? []).find(step => step.name === 'Save the pricing catalog source snapshot')
        if (tauriSave !== undefined) {
          expect(tauriSave.uses, file).toBe('./.github/actions/save-cache-snapshot')
          expect(tauriSave.with).toEqual({
            kind: 'tauri-tools',
            key: expression('steps.setup.outputs.tauri-cache-key'),
          })
          expect(tauriSave.if).toContain('tauri-save-required == \'true\'')
          // Only the CI platform jobs can run on macOS, so only they need
          // the exclusion in the condition.
          if (file.endsWith('ci.yaml'))
            expect(tauriSave.if).toContain('runner.os != \'macOS\'')
        }
        expect(spinnerSave, `${file}:${jobName}`).toBeDefined()
        expect(spinnerSave.with).toEqual({
          kind: 'spinners',
          key: expression(file.endsWith('ci.yaml')
            ? 'steps.setup.outputs.spinner-cache-key'
            : 'steps.setup.outputs.spinner-cache-key'),
        })
        expect(pricingSave, `${file}:${jobName}`).toBeDefined()
        expect(pricingSave.with).toEqual({
          kind: 'model-catalog',
          key: expression('steps.setup.outputs.model-catalog-cache-key'),
        })
      }
    }
    // The artifact macOS job has no Tauri save step at all; the CI macOS
    // job's save step carries the runner exclusion that the check above
    // asserts.
    const macos = yaml('.github/workflows/desktop-artifacts.yaml').jobs.macos
    expect(macos.steps.some(step => step.name === 'Save the Tauri tool snapshot')).toBe(false)
  })

  it('keys the Tauri tools by the resolved Tauri CLI and keeps the spinner and pricing subtrees in their cache directories', () => {
    const tauri = setupSteps().find(step => step.id === 'tauri-restore')
    const keys = setupSteps().find(step => step.id === 'tool-keys')
    expect(keys.run).toContain('tauri_cli_hash="$(node scripts/tauri-cli-version.mjs --hash)"')
    expect(keys.run).toContain('--kind tauri-tools --hash "$tauri_cli_hash"')
    expect(tauri.with.key).toBe(expression('steps.tool-keys.outputs.tauri'))
    const spinners = setupSteps().find(step => step.id === 'spinners-restore')
    expect(spinners.with.kind).toBe('spinners')
    expect(spinners.with.key).toBe(expression('steps.tool-keys.outputs.spinners'))
    expect(rootActivePath('spinners', 'spinners', { RUNNER_OS: 'Linux', HOME: '/home/fixture' }, '/work')).toBe('/home/fixture/.cache/awesome-claude-spinners/spinners')
    const pricing = setupSteps().find(step => step.id === 'model-catalog-restore')
    expect(pricing.with.kind).toBe('model-catalog')
    expect(pricing.with.key).toBe(expression('steps.tool-keys.outputs[\'model-catalog\']'))
    expect(rootActivePath('model-catalog', 'sources', { RUNNER_OS: 'Linux', HOME: '/home/fixture' }, '/work')).toBe('/home/fixture/.cache/leapmux-model-catalog/sources')
  })

  it('gives every job that compiles the companion the models that its build needs', () => {
    const steps = setupSteps()
    const at = name => steps.findIndex(step => step.name === name)
    const restore = at('Restore the models of the text recognition')
    const fetch = at('Put the models of the text recognition into the companion')
    const save = at('Save the models of the text recognition')
    expect([restore, fetch, save]).toEqual([restore, restore + 1, restore + 2])
    expect(steps[restore].with).toEqual({
      kind: 'recognition-models',
      key: expression('steps.tool-keys.outputs[\'recognition-models\']'),
      writer: 'true',
    })
    expect(steps[fetch].run).toBe('node scripts/fetch-recognition-models.mjs')
    // The script runs after a hit also, because the snapshot holds the user cache and the build reads the crate.
    expect(steps[fetch].if).toBe(steps[restore].if)
    expect(steps[save].with).toEqual({ kind: 'recognition-models', key: steps[restore].with.key })
    expect(steps[save].if).toBe('steps.recognition-models-restore.outputs.save-required == \'true\'')
    // The same condition installs Rust.
    expect(steps.find(step => step.name === 'Setup Rust').if).toBe(steps[restore].if)
    const keys = steps.find(step => step.id === 'tool-keys')
    expect(keys.env.RECOGNITION_MODELS_HASH).toContain('computer/rust/models.sha256')
  })

  it('restores and saves the compiled Renovate RE2 engine around the extraction', () => {
    const steps = yaml('.github/workflows/ci.yaml').jobs.linux.steps
    const index = name => steps.findIndex(step => step.name === name)
    const install = index('Install the pinned Renovate packages')
    const restore = index('Restore the compiled Renovate RE2 engine')
    const extract = index('Validate Renovate dependency extraction')
    const save = index('Save the compiled Renovate RE2 engine')
    // bun install replaces a package directory that it installs anew, with
    // a restored engine in it, so the restore follows the install and the
    // save follows the extraction that validates the engine.
    expect(install).toBeGreaterThanOrEqual(0)
    expect(restore).toBeGreaterThan(install)
    expect(extract).toBeGreaterThan(restore)
    expect(save).toBeGreaterThan(extract)
    expect(steps[install].run).toBe('task install-renovate-packages')
    expect(steps[restore].uses).toBe('./.github/actions/build-output-cache')
    expect(steps[save].uses).toBe('./.github/actions/save-cache-snapshot')
    const keys = steps.find(step => step.id === 're2-key')
    expect(keys.env.CACHE_HASH).toContain('hashFiles(\'.github/renovate/bun.lock\')')
    expect(keys.env.CACHE_HASH).toContain('hashFiles(\'Taskfile.yaml\', \'scripts/task-state.mjs\')')
    expect(keys.run).toContain('key --kind renovate-re2')
    expect(keys.run).toContain('restore-keys --kind renovate-re2')
    expect(steps[restore].with.key).toBe(expression('steps.re2-key.outputs.key'))
    expect(steps[save].with.key).toBe(steps[restore].with.key)
    expect(steps[save].if).toContain('steps.re2-restore.outputs.save-required == \'true\'')
  })

  it('refreshes the Go key each UTC week and keeps the Rust key weekly-stable', () => {
    const dir = fixture()
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'go'), '#!/bin/sh\nprintf "%s\\n" "$FIXTURE_GOCACHE"\n')
    chmodSync(join(bin, 'go'), 0o755)
    const cli = `${root}/scripts/cache-snapshot.mjs`
    const run = step => step.run
      .replaceAll(/\$\{\{\s*hashFiles\([^)]*\)\s*\}\}/g, 'a'.repeat(64))
      .replaceAll('node scripts/cache-snapshot.mjs', `node '${cli}'`)
    const goBuild = setupSteps().find(step => step.id === 'go-build')
    const rustBuild = setupSteps().find(step => step.id === 'rust-build')
    const keys = []
    const prefixes = []
    for (const week of ['2026-W53', '2027-W01', '2027-W01']) {
      const weekDir = fixture()
      const result = runShell(run(goBuild), weekDir, {
        FIXTURE_GOCACHE: join(weekDir, 'go-cache'),
        CACHE_WEEK: week,
        RUNNER_OS: 'Linux',
        RUNNER_ARCH: 'ARM64',
        CACHE_IMAGE: 'ubuntu24',
        GOLANG_VERSION: '1.27.1',
        GITHUB_REF: 'refs/heads/main',
        GITHUB_EVENT_NAME: 'push',
        RUNNER_TEMP: weekDir,
      }, bin)
      expect(result.status, result.stderr).toBe(0)
      const output = outputFile(weekDir)
      keys.push(/^key=(.*)$/m.exec(output)?.[1])
      prefixes.push(/^restore-prefix=(.*)$/m.exec(output)?.[1])
      expect(keys.at(-1)).toEndWith(`-${week}`)
    }
    expect(keys[0]).not.toBe(keys[1])
    expect(keys[1]).toBe(keys[2])
    expect(new Set(prefixes).size).toBe(1)
    expect(prefixes[0]).not.toContain('2026-W53')
    expect(prefixes[0]).not.toContain('2027-W01')
    // The composed key belongs to this generation.
    const validated = validateCacheKey('native-go', keys[1], {
      RUNNER_OS: 'Linux',
      RUNNER_ARCH: 'ARM64',
      CACHE_IMAGE: 'ubuntu24',
      GOLANG_VERSION: '1.27.1',
    })
    expect(validated.week).toBe('2027-W01')
    // The Rust key ignores the week entirely.
    const rustRuns = new Set(['2027-W01', '2027-W02'].map((week) => {
      const weekDir = fixture()
      const result = runShell(run(rustBuild), weekDir, {
        CACHE_WEEK: week,
        RUNNER_OS: 'Linux',
        RUNNER_ARCH: 'ARM64',
        CACHE_IMAGE: 'ubuntu24',
        RUST_VERSION: '1.99.0',
        GITHUB_REF: 'refs/heads/main',
        GITHUB_EVENT_NAME: 'push',
        RUNNER_TEMP: weekDir,
      }, bin)
      expect(result.status, result.stderr).toBe(0)
      return /^key=(.*)$/m.exec(outputFile(weekDir))?.[1]
    }))
    expect(rustRuns.size).toBe(1)
    expect([...rustRuns][0]).toContain('rust-build-3-Linux-ARM64-ubuntu24-rust1.99.0-')
  })

  it('classifies the installer caches and leaves them out of every project snapshot', () => {
    // No policy root collects a toolchain or an installer directory.
    for (const kind of cacheKinds()) {
      const text = JSON.stringify(kind)
      expect(text).not.toMatch(/rustup|toolchain|node_modules\/bun|setup-go|setup-node/)
    }
    // The site workflow keeps setup-go's own cache off (see the site tests).
    const setupGo = setupSteps().find(step => step.name === 'Setup Go')
    expect(String(setupGo.with.cache)).toBe('false')
  })
})

describe('cache workflow execution', () => {
  const contentHash = 'a'.repeat(64)
  function environment(dir) {
    return {
      RUNNER_OS: 'Linux',
      RUNNER_ARCH: 'X64',
      CACHE_IMAGE: 'ubuntu24',
      CACHE_WEEK: '2026-W45',
      GOLANG_VERSION: '1.27.1',
      RUST_VERSION: '1.99.0',
      BUN_VERSION: '1.4.4',
      PROTOC_VERSION: '36.2',
      BUF_VERSION: '1.75.0',
      TASK_VERSION: '3.54.0',
      RUNNER_TEMP: dir,
      HOME: join(dir, 'home'),
      GOCACHE: '',
    }
  }
  function evaluate(value, env, inputs = {}, outputs = {}) {
    return String(value).replaceAll(/\$\{\{([^}]+)\}\}/g, (_, rawBody) => {
      const body = rawBody.trim()
      if (body.startsWith('hashFiles('))
        return contentHash
      if (body.startsWith('runner.')) {
        return body === 'runner.os'
          ? env.RUNNER_OS
          : env.RUNNER_ARCH
      }
      if (body.startsWith('env.'))
        return env[body.slice(4)] ?? ''
      if (body.startsWith('inputs.'))
        return inputs[body.slice(7)] ?? ''
      const step = /^steps\.([\w-]+)\.outputs(?:\.([\w-]+)|\[['"]([\w-]+)['"]\])$/.exec(body)
      if (step)
        return outputs[step[1]]?.[step[2] ?? step[3]] ?? ''
      throw new Error(`Unsupported workflow expression in the execution fixture: ${body}`)
    })
  }
  function execute(step, dir, env, { inputs = {}, fakeBin, outputs = {} } = {}) {
    const script = evaluate(step.run, env, inputs, outputs)
      .replaceAll('node scripts/cache-snapshot.mjs', `node '${root}/scripts/cache-snapshot.mjs'`)
      .replaceAll('node scripts/download-go-modules.mjs', `node '${root}/scripts/download-go-modules.mjs'`)
      .replaceAll('node scripts/download-cli-tools.mjs', `node '${root}/scripts/download-cli-tools.mjs'`)
      .replaceAll('node scripts/tauri-cli-version.mjs', `node '${root}/scripts/tauri-cli-version.mjs'`)
    return runShell(script, dir, {
      ...env,
      ...Object.fromEntries(Object.entries(step.env ?? {}).map(([key, value]) => [
        key,
        evaluate(value, env, inputs, outputs),
      ])),
    }, fakeBin)
  }

  it('exports the Go cache path that the snapshot policy consumes', () => {
    const dir = fixture()
    const env = environment(dir)
    const bin = join(dir, 'bin')
    mkdirSync(bin)
    writeFileSync(join(bin, 'go'), '#!/bin/sh\nprintf "%s\\n" "$FIXTURE_GOCACHE"\n')
    chmodSync(join(bin, 'go'), 0o755)
    const active = join(dir, 'go-active')
    const result = execute(actionSteps('.github/actions/setup-build/action.yaml').find(step => step.id === 'go-build'), dir, { ...env, FIXTURE_GOCACHE: active }, { fakeBin: bin })
    expect(result.status, result.stderr).toBe(0)
    const exported = fields(outputFile(dir, 'environment'))
    expect(exported.GOCACHE).toBe(active)
    expect(rootActivePath('native-go', 'gocache', {
      ...env,
      ...exported,
    }, dir)).toBe(active)
  })

  it('produces a Rust key accepted by its actual snapshot policy', () => {
    const dir = fixture()
    const env = environment(dir)
    const result = execute(actionSteps('.github/actions/setup-build/action.yaml').find(step => step.id === 'rust-build'), dir, env)
    expect(result.status, result.stderr).toBe(0)
    expect(() => validateCacheKey('native-rust', fields(outputFile(dir)).key, env)).not.toThrow()
  })

  it('hashes the lockfile of each Rust workspace in both Rust cache keys', () => {
    const lockfiles = ['desktop/rust/Cargo.lock', 'computer/rust/Cargo.lock']
    const downloads = actionSteps('.github/actions/dependency-caches/action.yaml').find(step => step.id === 'paths').env.CARGO_HASH
    const build = actionSteps('.github/actions/setup-build/action.yaml').find(step => step.id === 'rust-build').run
    for (const lockfile of lockfiles) {
      expect(downloads).toContain(`'${lockfile}'`)
      expect(build).toContain(`'${lockfile}'`)
      // The features of a manifest select the compiled outputs, and a lockfile does not record them.
      expect(build).toContain(`'${lockfile.replace('.lock', '.toml')}'`)
    }
  })

  it('fetches the crates of each Rust workspace into one payload, and fails when one of them fails', () => {
    const step = actionSteps('.github/actions/dependency-caches/action.yaml').find(entry => entry.name === 'Fetch the Cargo registry into the isolated payload')
    expect(step['working-directory']).toBeUndefined()
    for (const failing of ['', 'desktop/rust', 'computer/rust']) {
      const dir = fixture()
      for (const workspace of ['desktop/rust', 'computer/rust'])
        mkdirSync(join(dir, workspace), { recursive: true })
      const bin = join(dir, 'bin')
      mkdirSync(bin)
      writeFileSync(join(bin, 'cargo'), '#!/bin/sh\nworkspace="$(basename "$(dirname "$PWD")")/$(basename "$PWD")"\nprintf "%s %s %s\\n" "$workspace" "$CARGO_HOME" "$*" >> "$FIXTURE_ROOT/fetched"\n[ "$workspace" != "$FIXTURE_FAILING" ]\n')
      chmodSync(join(bin, 'cargo'), 0o755)
      const result = execute(step, dir, { ...environment(dir), FIXTURE_ROOT: dir, FIXTURE_FAILING: failing }, {
        fakeBin: bin,
        outputs: { paths: { 'cargo-payload': '/payload' } },
      })
      expect(result.status === 0, result.stderr).toBe(failing === '')
      if (failing === '')
        expect(readFileSync(join(dir, 'fetched'), 'utf8')).toBe('desktop/rust /payload fetch --locked\ncomputer/rust /payload fetch --locked\n')
    }
  })

  it('populates the selected site dependency payload', () => {
    const dir = fixture()
    const env = environment(dir)
    const step = actionSteps('.github/actions/dependency-caches/action.yaml').find(entry => entry.id === 'paths')
    const result = execute(step, dir, env, {
      inputs: {
        'go-scope': 'site',
        'go': 'true',
        'bun': 'false',
        'cargo': 'false',
      },
    })
    expect(result.status, result.stderr).toBe(0)
    const output = fields(outputFile(dir))
    expect(output['go-kind']).toBe('site-go-modules')
    expect(output['go-directory']).toBe('site')
    expect(output['go-work']).toBe('off')
    expect(output['go-payload']).toBe(join(dir, '.tmp', 'ci-cache', 'snapshots', 'site-go-modules', 'payload', 'gomod'))
  })

  it('downloads the site dependency graph instead of the parent workspace graph', () => {
    const dir = fixture()
    mkdirSync(join(dir, 'workspace'))
    mkdirSync(join(dir, 'site'))
    writeFileSync(join(dir, 'go.work'), 'go 1.24\nuse ./workspace\n')
    writeFileSync(join(dir, 'workspace', 'go.mod'), 'module example.com/workspace\ngo 1.24\n')
    writeFileSync(join(dir, 'site', 'go.mod'), 'module example.com/site\ngo 1.24\nrequire example.com/site-dep v1.0.0\n')
    const proxy = join(dir, 'proxy', 'example.com', 'site-dep', '@v')
    mkdirSync(proxy, { recursive: true })
    const mod = 'module example.com/site-dep\ngo 1.24\n'
    writeFileSync(join(proxy, 'v1.0.0.mod'), mod)
    writeFileSync(join(proxy, 'v1.0.0.info'), '{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}\n')
    writeFileSync(join(proxy, 'v1.0.0.zip'), createStoredZip({ 'example.com/site-dep@v1.0.0/go.mod': mod, 'example.com/site-dep@v1.0.0/dep.go': 'package sitedep\nfunc Value() int { return 42 }\n' }))
    for (const name of GO_TOOL_NAMES) {
      const directory = join(dir, 'tools', name)
      const dependency = `example.com/tool-${name}`
      const module = `module ${dependency}\ngo 1.24\n`
      mkdirSync(directory, { recursive: true })
      writeFileSync(join(directory, 'go.mod'), `module example.com/${name}\ngo 1.24\nrequire ${dependency} v1.0.0\n`)
      const proxy = join(dir, 'proxy', dependency, '@v')
      mkdirSync(proxy, { recursive: true })
      writeFileSync(join(proxy, 'v1.0.0.mod'), module)
      writeFileSync(join(proxy, 'v1.0.0.info'), '{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}\n')
      writeFileSync(join(proxy, 'v1.0.0.zip'), createStoredZip({ [`${dependency}@v1.0.0/go.mod`]: module }))
    }
    const env = {
      ...environment(dir),
      GOPROXY: pathToFileURL(join(dir, 'proxy')).href,
      GOSUMDB: 'off',
      GOPRIVATE: '',
      GONOPROXY: '',
      GOTOOLCHAIN: 'local',
      GOWORK: '',
      GOFLAGS: '',
    }
    const steps = actionSteps('.github/actions/dependency-caches/action.yaml')
    const paths = steps.find(step => step.id === 'paths')
    const inputs = { 'go-scope': 'site' }
    expect(execute(paths, dir, env, { inputs }).status).toBe(0)
    const locations = fields(outputFile(dir))
    const download = steps.find(step => step.name === 'Download the Go modules into the isolated payload')
    const result = execute(download, join(dir, 'site'), env, {
      inputs,
      outputs: { paths: locations },
    })
    expect(result.status, result.stderr).toBe(0)
    expect(existsSync(join(locations['go-payload'], 'cache', 'download', 'example.com', 'site-dep', '@v', 'v1.0.0.zip'))).toBe(true)
    for (const name of GO_TOOL_NAMES)
      expect(existsSync(join(locations['go-payload'], 'cache', 'download', 'example.com', `tool-${name}`, '@v', 'v1.0.0.zip'))).toBe(false)
    const workspaceInputs = { 'go-scope': 'workspace' }
    expect(execute(paths, dir, env, { inputs: workspaceInputs }).status).toBe(0)
    const workspaceLocations = fields(outputFile(dir))
    expect(workspaceLocations['go-directory']).toBe('.')
    expect(workspaceLocations['go-work']).toBe('')
    const workspaceDownload = execute(download, dir, env, {
      inputs: workspaceInputs,
      outputs: { paths: workspaceLocations },
    })
    expect(workspaceDownload.status, workspaceDownload.stderr).toBe(0)
    expect(existsSync(join(workspaceLocations['go-payload'], 'cache', 'download', 'example.com', 'site-dep', '@v', 'v1.0.0.zip'))).toBe(false)
    for (const name of GO_TOOL_NAMES)
      expect(existsSync(join(workspaceLocations['go-payload'], 'cache', 'download', 'example.com', `tool-${name}`, '@v', 'v1.0.0.zip'))).toBe(true)
  })

  it('rejects an invalid dependency scope without interpreting it as shell code', () => {
    const dir = fixture()
    const marker = join(dir, 'must-not-exist')
    const step = actionSteps('.github/actions/dependency-caches/action.yaml').find(entry => entry.id === 'paths')
    const result = execute(step, dir, environment(dir), {
      inputs: { 'go-scope': `site"; touch "${marker}"; #` },
    })
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('Invalid go-scope')
    expect(existsSync(marker)).toBe(false)
  })

  /** A frontend/bun.lock in `dir` that resolves the Tauri CLI at `version`. */
  function tauriLockfile(dir, version) {
    mkdirSync(join(dir, 'frontend'), { recursive: true })
    writeFileSync(join(dir, 'frontend', 'bun.lock'), `{\n  "packages": {\n    "@tauri-apps/cli": ["@tauri-apps/cli@${version}", "", {}, "sha512-x"],\n  }\n}\n`)
  }

  it('rotates the Tauri tool key with the resolved Tauri CLI version and nothing else', () => {
    const step = actionSteps('.github/actions/setup-build/action.yaml').find(entry => entry.id === 'tool-keys')
    const tauriKey = (version) => {
      const dir = fixture()
      tauriLockfile(dir, version)
      const result = execute(step, dir, environment(dir))
      expect(result.status, result.stderr).toBe(0)
      return fields(outputFile(dir)).tauri
    }
    expect(tauriKey('2.12.4')).toBe(tauriKey('2.12.4'))
    expect(tauriKey('2.13.0')).not.toBe(tauriKey('2.12.4'))
    // A lockfile without the CLI fails the step instead of writing a key.
    const dir = fixture()
    mkdirSync(join(dir, 'frontend'))
    writeFileSync(join(dir, 'frontend', 'bun.lock'), '{ "packages": {} }\n')
    const failed = execute(step, dir, environment(dir))
    expect(failed.status).not.toBe(0)
    expect(failed.stderr).toContain('resolves no @tauri-apps/cli package')
    expect(outputFile(dir)).toBe('')
  })

  it('generates valid tool, site, and Renovate keys through the policy CLI', () => {
    for (const [file, id, kinds, inputs] of [
      [
        '.github/actions/setup-build/action.yaml',
        'tool-keys',
        {
          'apt': 'apt-packages',
          'homebrew': 'homebrew-downloads',
          'tauri': 'tauri-tools',
          'spinners': 'spinners',
          'model-catalog': 'model-catalog',
          'recognition-models': 'recognition-models',
        },
      ],
      [
        '.github/actions/setup-cli-tools/action.yaml',
        'tools',
        { key: 'cli-tools' },
        { tools: 'protoc,task' },
      ],
      [
        '.github/actions/install-test-browser/action.yaml',
        'locate',
        { key: 'chrome-for-testing' },
      ],
      [
        '.github/workflows/publish-site.yaml',
        'site-key',
        { key: 'site-go' },
      ],
      [
        '.github/workflows/ci.yaml',
        're2-key',
        { key: 'renovate-re2' },
      ],
    ]) {
      const dir = fixture()
      const env = environment(dir)
      tauriLockfile(dir, '2.12.4')
      const document = yaml(file)
      const steps = document.runs?.steps ?? Object.values(document.jobs).flatMap(job => job.steps ?? [])
      const result = execute(steps.find(step => step.id === id), dir, env, { inputs: inputs ?? {} })
      expect(result.status, result.stderr).toBe(0)
      const output = fields(outputFile(dir))
      for (const [name, kind] of Object.entries(kinds)) expect(() => validateCacheKey(kind, output[name], env)).not.toThrow()
      if (id === 're2-key')
        expect(output.key.startsWith(output['restore-keys'])).toBe(true)
      if (id === 'tools') {
        // The tools directory joins the PATH, and the job records the key of
        // the tool set that it installed.
        expect(outputFile(dir, 'path').trim()).toBe(cliToolsBinDir(env, dir))
        expect(cliToolsBinDir(env, dir)).toBe(join(rootActivePath('cli-tools', 'tools', env, dir), 'bin'))
        expect(fields(outputFile(dir, 'environment')).LEAPMUX_CLI_TOOLS_KEY).toBe(output.key)
      }
    }
  })

  it('installs the test browser into the snapshot root and exports its executable', () => {
    const install = actionSteps('.github/actions/install-test-browser/action.yaml').find(step => step.id === 'install')
    for (const [os, binary] of [
      ['Linux', 'leapmux'],
      // The fake is a shell script, which a Windows host runs under an .exe
      // name only as a real executable, so only another host checks this case.
      ...(process.platform === 'win32'
        ? []
        : [
            ['Windows', 'leapmux.exe'],
          ]),
    ]) {
      const dir = fixture()
      const env = {
        ...environment(dir),
        RUNNER_OS: os,
        USERPROFILE: join(dir, 'home'),
      }
      const browserDir = rootActivePath('chrome-for-testing', 'browser', env, dir)
      // The fake binary records its arguments and prints the executable, as
      // `leapmux daemon worker browser install -q` does.
      writeFileSync(join(dir, binary), '#!/bin/sh\nprintf "%s\\n" "$@" > args\nprintf "/fixture/chrome\\n"\n')
      chmodSync(join(dir, binary), 0o755)
      const result = execute(install, dir, env, {
        outputs: {
          restore: { 'active-path': browserDir },
        },
      })
      expect(result.status, result.stderr).toBe(0)
      expect(readFileSync(join(dir, 'args'), 'utf8').trim().split('\n')).toEqual([
        'daemon',
        'worker',
        'browser',
        'install',
        '--dir',
        browserDir,
        '-q',
      ])
      expect(fields(outputFile(dir)).executable).toBe('/fixture/chrome')
      expect(fields(outputFile(dir, 'environment')).LEAPMUX_TEST_BROWSER_EXECUTABLE).toBe('/fixture/chrome')
    }

    // A failed install fails the step and exports no executable.
    const failed = fixture()
    writeFileSync(join(failed, 'leapmux'), '#!/bin/sh\necho "the download failed" >&2\nexit 1\n')
    chmodSync(join(failed, 'leapmux'), 0o755)
    const env = environment(failed)
    const result = execute(install, failed, env, {
      outputs: {
        restore: {
          'active-path': rootActivePath('chrome-for-testing', 'browser', env, failed),
        },
      },
    })
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('the download failed')
    expect(outputFile(failed)).toBe('')
    expect(outputFile(failed, 'environment')).toBe('')
  })

  it('isolates APT downloads by the enabled package sets', () => {
    const step = actionSteps('.github/actions/setup-build/action.yaml').find(entry => entry.id === 'tool-keys')
    const keys = (desktop, shells) => {
      const dir = fixture()
      tauriLockfile(dir, '2.12.4')
      const result = execute(step, dir, environment(dir), {
        inputs: { 'setup-desktop': desktop, 'test-shells': shells },
      })
      expect(result.status, result.stderr).toBe(0)
      return fields(outputFile(dir))
    }
    const desktop = keys('true', 'false')
    const shells = keys('false', 'true')
    const both = keys('true', 'true')
    expect(new Set([desktop.apt, shells.apt, both.apt]).size).toBe(3)
    expect(both.homebrew).toBe(shells.homebrew)
  })

  it('refuses a second tool set in one job and accepts the same tool set again', () => {
    const locate = actionSteps('.github/actions/setup-cli-tools/action.yaml').find(step => step.id === 'tools')
    const run = (dir, env, tools) => execute(locate, dir, env, {
      inputs: { tools },
    })
    const dir = fixture()
    const env = environment(dir)
    const first = run(dir, env, 'protoc,buf,task')
    expect(first.status, first.stderr).toBe(0)
    const installed = fields(outputFile(dir, 'environment')).LEAPMUX_CLI_TOOLS_KEY
    expect(installed).toBeTruthy()
    // The same set in another spelling is the same archive.
    const again = run(fixture(), { ...env, LEAPMUX_CLI_TOOLS_KEY: installed }, 'task,buf,protoc')
    expect(again.status, again.stderr).toBe(0)
    const other = run(fixture(), { ...env, LEAPMUX_CLI_TOOLS_KEY: installed }, 'task')
    expect(other.status).not.toBe(0)
    expect(other.stdout).toContain('setup-cli-tools already installed another tool set in this job.')
  })

  it('keys the tool snapshot with the recipe hash and the tool-set hash, and refuses an empty recipe hash', () => {
    const locate = actionSteps('.github/actions/setup-cli-tools/action.yaml').find(step => step.id === 'tools')
    expect(locate.env.DOWNLOAD_RECIPE_HASH).toBe(expression('hashFiles(\'scripts/download-cli-tools.mjs\', \'scripts/cli-tools.sha256\')'))
    const dir = fixture()
    const env = environment(dir)
    const result = execute(locate, dir, env, {
      inputs: { tools: 'task' },
    })
    expect(result.status, result.stderr).toBe(0)
    expect(validateCacheKey('cli-tools', fields(outputFile(dir)).key, env).hash).toBe(`${contentHash}-${toolIdentityHash('task', env)}`)
    // A hashFiles call that matches nothing evaluates to ''. The key then
    // fails validation instead of never rotating.
    const empty = fixture()
    const failed = execute({
      ...locate,
      env: { ...locate.env, DOWNLOAD_RECIPE_HASH: '' },
    }, empty, environment(empty), {
      inputs: { tools: 'task' },
    })
    expect(failed.status).not.toBe(0)
    expect(outputFile(empty)).toBe('')
  })

  it('fails the locate step when a key command fails, instead of writing an empty key', () => {
    const locate = actionSteps('.github/actions/setup-cli-tools/action.yaml').find(step => step.id === 'tools')
    const dir = fixture()
    const env = environment(dir)
    delete env.RUNNER_ARCH
    const result = execute(locate, dir, env, {
      inputs: { tools: 'task' },
    })
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('RUNNER_ARCH')
    expect(outputFile(dir)).toBe('')
  })

  it('runs a simulated step without the job state of the CI job that runs the test', () => {
    // A CI job that runs this suite has already run setup-cli-tools and the
    // other setup steps, so its environment holds their GITHUB_ENV writes and
    // the runner's own variables. None of them may reach a simulated step.
    const leaked = {
      LEAPMUX_CLI_TOOLS_KEY: 'cli-tools-1-Linux-X64-of-the-outer-job',
      RUNNER_ARCH: 'X64',
      GITHUB_WORKSPACE: '/home/runner/work/leapmux/leapmux',
      GOMODCACHE: '/home/runner/.cache/go-mod',
      PROTOC_VERSION: '1.0',
    }
    const saved = Object.fromEntries(Object.keys(leaked).map(name => [
      name,
      process.env[name],
    ]))
    Object.assign(process.env, leaked)
    try {
      for (const name of Object.keys(leaked))
        expect(inheritedEnvironment()).not.toHaveProperty(name)
      expect(inheritedEnvironment().PATH).toBe(process.env.PATH)
      const locate = actionSteps('.github/actions/setup-cli-tools/action.yaml').find(step => step.id === 'tools')
      const dir = fixture()
      const result = execute(locate, dir, environment(dir), {
        inputs: { tools: 'task' },
      })
      expect(result.status, `${result.stdout}${result.stderr}`).toBe(0)
      const absent = fixture()
      const env = environment(absent)
      delete env.RUNNER_ARCH
      expect(execute(locate, absent, env, {
        inputs: { tools: 'task' },
      }).stderr).toContain('RUNNER_ARCH')
    }
    finally {
      for (const [name, value] of Object.entries(saved)) {
        if (value === undefined)
          delete process.env[name]
        else
          process.env[name] = value
      }
    }
  })

  it('exposes the validated activation result for a partial transport hit', () => {
    const dir = fixture()
    const env = {
      ...environment(dir),
      GOMODCACHE: join(dir, 'active'),
    }
    const key = `go-modules-3-Linux-${contentHash}`
    const payload = join(dir, '.tmp', 'ci-cache', 'snapshots', 'go-modules', 'payload')
    mkdirSync(payload, { recursive: true })
    writeFileSync(join(payload, 'partial'), 'missing required root')
    const action = yaml('.github/actions/build-output-cache/action.yaml')
    const outputs = {
      restore: { 'cache-hit': 'true', 'cache-matched-key': key },
    }
    const result = execute(action.runs.steps.find(step => step.id === 'activate'), dir, env, {
      inputs: { kind: 'go-modules', key, writer: 'true' },
      outputs,
    })
    expect(result.status, result.stderr).toBe(0)
    outputs.activate = fields(outputFile(dir))
    expect(evaluate(action.outputs['cache-hit'].value, env, {}, outputs)).toBe('false')
    expect(evaluate(action.outputs['save-required'].value, env, {}, outputs)).toBe('false')
  })

  it('forwards the matched key of a transport fallback and of a miss to the activation', () => {
    const action = yaml('.github/actions/build-output-cache/action.yaml')
    const activate = action.runs.steps.find(step => step.id === 'activate')
    const runActivation = (restore) => {
      const dir = fixture()
      const env = {
        ...environment(dir),
        GOCACHE: join(dir, 'go-build'),
        GOLANGCI_LINT_CACHE: '',
      }
      const key = cacheKey('native-go', { hash: contentHash, week: env.CACHE_WEEK }, env)
      const fallbackKey = cacheKey('native-go', {
        hash: 'b'.repeat(64),
        week: '2026-W44',
      }, env)
      const payload = join(dir, '.tmp', 'ci-cache', 'snapshots', 'native-go', 'payload', 'gocache')
      mkdirSync(payload, { recursive: true })
      writeFileSync(join(payload, 'entry'), 'fallback build output')
      const result = execute(activate, dir, env, {
        inputs: { kind: 'native-go', key, writer: 'false' },
        outputs: {
          restore: restore(fallbackKey),
        },
      })
      return {
        result,
        records: fields(outputFile(dir)),
        active: env.GOCACHE,
      }
    }
    // A reader that the transport served from a restore-keys prefix
    // activates the fallback, so the key must reach the script.
    const fallback = runActivation(fallbackKey => ({ 'cache-hit': 'false', 'cache-matched-key': fallbackKey }))
    expect(fallback.result.status, fallback.result.stderr).toBe(0)
    expect(fallback.records.outcome).toBe('activated-fallback')
    expect(readFileSync(join(fallback.active, 'entry'), 'utf8')).toBe('fallback build output')
    // A miss sets neither transport output; the empty key is no match.
    const miss = runActivation(() => ({}))
    expect(miss.result.status, miss.result.stderr).toBe(0)
    expect(miss.records.outcome).toBe('miss')
    expect(`${miss.result.stdout}${miss.result.stderr}`).not.toContain('Ignoring the restored')
  })

  it('resolves every transport payload through the policy before lookup', () => {
    const action = yaml('.github/actions/build-output-cache/action.yaml')
    const resolver = action.runs.steps.find(step => step.id === 'paths')
    const restore = action.runs.steps.find(step => step.id === 'restore')
    expect(restore.with.path).toBe(expression('steps.paths.outputs.payload'))
    const save = yaml('.github/actions/save-cache-snapshot/action.yaml').runs.steps.find(step => step.id === 'save')
    expect(save.with.path).toBe(expression('steps.prepare.outputs.archive-path'))
    for (const kind of cacheKinds()) {
      const dir = fixture()
      const env = environment(dir)
      const policy = cachePolicy(kind)
      const key = cacheKey(kind, {
        hash: policy.hashSegment === 'required'
          ? contentHash
          : undefined,
        week: policy.keyedByWeek ? env.CACHE_WEEK : undefined,
      }, env)
      const result = execute(resolver, dir, env, {
        inputs: { kind, key },
      })
      expect(result.status, result.stderr).toBe(0)
      expect(fields(outputFile(dir)).payload).toBe(join(dir, '.tmp', 'ci-cache', 'snapshots', kind, 'payload'))
    }
  })

  it('uses declared step outputs in parent action outputs and workflow conditions', () => {
    for (const file of [
      ...workflowFiles,
      ...actionFiles,
    ]) {
      const document = yaml(file)
      const scopes = document.jobs
        ? Object.values(document.jobs).map(job => ({ steps: job.steps ?? [], values: job.steps ?? [] }))
        : [
            {
              steps: document.runs?.steps ?? [],
              values: [
                document.outputs ?? {},
                ...(document.runs?.steps ?? []),
              ],
            },
          ]
      for (const scope of scopes) {
        for (const match of JSON.stringify(scope.values).matchAll(/steps\.([\w-]+)\.outputs(?:\.([\w-]+)|\[['"]([\w-]+)['"]\])/g)) {
          const step = scope.steps.find(entry => entry.id === match[1])
          expect(step, `${file}: missing step ${match[1]}`).toBeDefined()
          if (String(step.uses).startsWith('./.github/actions/'))
            expect(yaml(`${step.uses.slice(2)}/action.yaml`).outputs, `${file}: ${match[0]}`).toHaveProperty(match[2] ?? match[3])
        }
      }
    }
  })

  it('supplies the validated image build arguments to the cache export', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const image = steps.find(step => step.id === 'image')
    const browserImage = steps.find(step => step.id === 'browser-image')
    const exportStep = steps.find(step => step.with?.target === 'go-cache-files')
    expect(browserImage.with['build-args']).toBe(image.with['build-args'])
    expect(exportStep.with['build-args']).toContain(image.with['build-args'])
    expect(exportStep.with['build-args']).toContain('GO_CACHE_EXPORT_TOKEN=')
  })

  // GitHub blocks pull_request_target in a public repository unless an Actions
  // policy allows it. A workflow that uses the event ends with a startup failure,
  // and GitHub creates no job that could report the reason.
  it('uses no trigger that the default Actions policy blocks', () => {
    for (const file of workflowFiles) {
      // GitHub accepts one event name, a list of names, or a map.
      const triggers = yaml(file).on
      const events = typeof triggers === 'object' && !Array.isArray(triggers)
        ? Object.keys(triggers)
        : [triggers].flat()
      expect(events.length, `${file}: no trigger`).toBeGreaterThan(0)
      expect(events, file).not.toContain('pull_request_target')
    }
  })

  it('configures the PR labeler workflow safely without checking out untrusted code', () => {
    const workflow = yaml('.github/workflows/labeler.yaml')
    expect(Object.keys(workflow.on)).toEqual(['pull_request'])
    expect(workflow.on.pull_request.types).toEqual(['opened', 'synchronize', 'reopened'])
    expect(workflow.permissions).toEqual({ contents: 'read' })
    const job = workflow.jobs.labeler
    // A pull request from a fork gets a read-only token, so the job could only fail there.
    expect(job.if).toBe('github.event.pull_request.head.repo.full_name == github.repository')
    expect(job.permissions).toEqual({ 'contents': 'read', 'pull-requests': 'write' })
    expect(job.steps.some(step => String(step.uses ?? '').startsWith('actions/checkout@'))).toBe(false)
    const labelerStep = job.steps.find(step => String(step.uses ?? '').startsWith('actions/labeler@'))
    expect(labelerStep).toBeDefined()
    const configPath = labelerStep.with['configuration-path']
    expect(configPath).toBe('.github/labeler.yaml')
    const labelerConfig = yaml(configPath)
    expect(labelerConfig['changed-files-labels-limit']).toBeGreaterThan(0)
    const labelKeys = Object.keys(labelerConfig).filter(key => key !== 'changed-files-labels-limit' && key !== 'max-files-changed')
    expect(labelKeys.length).toBeGreaterThan(0)
    for (const label of labelKeys) {
      const rules = labelerConfig[label]
      expect(Array.isArray(rules), `${label} must declare an array of match rules`).toBe(true)
      expect(rules.length, `${label} must declare at least one match rule`).toBeGreaterThan(0)
    }
  })
})
