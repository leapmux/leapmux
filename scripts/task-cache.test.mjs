import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { appendFileSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, utimesSync, writeFileSync } from 'node:fs'
import { availableParallelism } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { afterAll, describe, expect, it } from 'bun:test'
import { ALL_ICON_FILES, ICO_FILE, TRAY_ICON_FILES } from '../desktop/rust/scripts/icon-set.mjs'
import { cacheKey, rootActivePath, rootPayloadPath } from './cache-policy.mjs'
import { activateCacheSnapshot, prepareCacheSnapshot } from './cache-snapshot.mjs'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { gitRepository, writeFiles } from './test-support.mjs'

const root = resolve(import.meta.dirname, '..')
const scratch = join(root, '.tmp')
const fixtures = []
const productionTaskfile = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
const maxConcurrentTasks = Math.min(8, Math.max(4, availableParallelism()))
let activeTasks = 0
const waitingTasks = []

async function withTaskSlot(fn) {
  if (activeTasks >= maxConcurrentTasks)
    await new Promise(resolve => waitingTasks.push(resolve))
  activeTasks += 1
  try {
    return await fn()
  }
  finally {
    activeTasks -= 1
    const next = waitingTasks.shift()
    if (next)
      next()
  }
}
const SQUARE_ICON = 'icons/leapmux-icon-square.svg'
const APPLE_TOUCH_ICON = 'frontend/public/icons/leapmux-icon-square-apple-touch.png'
const SITE_MERMAID_SOURCE = 'frontend/src/site/mermaidCard.ts'
const SITE_MERMAID_BUNDLE = 'site/assets/js/generated/mermaid-card.js'
const hostPlatform = {
  os: process.platform === 'win32'
    ? 'windows'
    : process.platform,
  arch: process.arch === 'x64'
    ? 'amd64'
    : process.arch,
}
const platforms = [
  {
    os: 'darwin',
    arch: 'arm64',
    triple: 'aarch64-apple-darwin',
    bundleArch: 'arm64',
  },
  {
    os: 'darwin',
    arch: 'amd64',
    triple: 'x86_64-apple-darwin',
    bundleArch: 'x86_64',
  },
  {
    os: 'linux',
    arch: 'arm64',
    triple: 'aarch64-unknown-linux-gnu',
    bundleArch: 'aarch64',
  },
  {
    os: 'linux',
    arch: 'amd64',
    triple: 'x86_64-unknown-linux-gnu',
    bundleArch: 'x86_64',
  },
  {
    os: 'windows',
    arch: 'amd64',
    triple: 'x86_64-pc-windows-msvc',
    bundleArch: 'x64',
  },
]

// Substitute only Task's platform functions. Task still evaluates its templates and file patterns.
// The compiler commands are replaced below, so these cases need no foreign toolchains.
function platformTemplates(value, platform) {
  if (typeof value === 'string') {
    return value.replace(/\{\{[\s\S]*?\}\}/g, template => template
      .replace(/\bOS\b/g, JSON.stringify(platform.os))
      .replace(/\bARCH\b/g, JSON.stringify(platform.arch)))
  }
  if (Array.isArray(value))
    return value.map(item => platformTemplates(item, platform))
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([key, item]) => [
      key,
      platformTemplates(item, platform),
    ]))
  }
  return value
}

function platformOutputs(platform) {
  const executable = platform.os === 'windows'
    ? '.exe'
    : ''
  const sidecar = `leapmux-desktop-service-${platform.triple}${executable}`
  switch (platform.os) {
    case 'darwin': return {
      sidecar,
      bundle: ['LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop', 'LeapMux Desktop.app/Contents/Info.plist', `LeapMuxDesktop_1.0.0_${platform.bundleArch}.dmg`],
    }
    case 'linux': return {
      sidecar,
      bundle: [
        'leapmux-desktop',
        sidecar,
        `leapmux-desktop_1.0.0_${platform.arch}.deb`,
        `leapmux-desktop_1.0.0_${platform.bundleArch}.AppImage`,
      ],
    }
    case 'windows': return {
      sidecar,
      bundle: [`LeapMuxDesktop_1.0.0_${platform.bundleArch}.msi`, sidecar, 'desktop/rust/target/release/LeapMuxDesktop.exe'],
    }
    default: throw new Error(`Unsupported fixture platform: ${platform.os}`)
  }
}

function write(dir, path, text = 'input') {
  const target = join(dir, path)
  mkdirSync(dirname(target), { recursive: true })
  writeFileSync(target, text)
}

// Run the real dependency and fingerprint rules with inexpensive build commands.
// The fixture outputs preserve the paths that downstream tasks read.
function fixture(platform = hostPlatform) {
  mkdirSync(scratch, { recursive: true })
  const dir = mkdtempSync(join(scratch, 'task-cache-'))
  fixtures.push(dir)
  const config = platformTemplates(productionTaskfile, platform)
  // Keep the baseline independent of the parent task's development environment.
  config.vars = {
    ...config.vars,
    VERSION: '1.0.0',
    COMMIT_HASH: 'abc123',
    COMMIT_TIME: 'commit-time',
    BUILD_TIME: '',
    BRANCH: 'main',
    LEAPMUX_DEV: '',
    NODE_ENV: '',
    FRONTEND_INSTALL_IGNORE_SCRIPTS: '',
    SPINNERS_CACHE_DIR: join(dir, 'spinner-cache'),
  }
  delete config.dotenv
  const outputs = {
    'install-frontend-deps': ['frontend/node_modules/package/index.js'],
    'install-site-deps': [
      'site/node_modules/.bin/pagefind',
      'site/node_modules/.bin/wrangler',
      'site/node_modules/asciinema-player/dist/bundle/asciinema-player.min.js',
    ],
    'generate-proto': ['backend/generated/proto/agent.pb.go', 'frontend/src/generated/proto/agent_pb.ts'],
    'generate-contracts': ['backend/generated/contracts/wire.go', 'frontend/src/generated/contracts/wire.ts', 'desktop/rust/src/generated/contracts.rs'],
    'fetch-spinners': ['spinner-cache/spinners/default.json'],
    'generate-spinners': ['frontend/src/spinners/default.json'],
    'generate-frontend-icons': [
      'frontend/public/icons/leapmux-icon.ico',
      'frontend/public/icons/leapmux-icon.svg',
      'frontend/public/icons/leapmux-icon-16.png',
      'frontend/public/icons/leapmux-icon-32.png',
      'frontend/public/icons/leapmux-icon-192.png',
      'frontend/public/icons/leapmux-icon-512.png',
      'frontend/public/icons/leapmux-icon-maskable-512.png',
      APPLE_TOUCH_ICON,
    ],
    'copy-frontend-notice': ['frontend/public/NOTICE.html'],
    'generate-sqlc-hub': ['backend/internal/hub/store/sqlite/generated/db/querier.go', 'backend/internal/hub/store/postgres/generated/db/querier.go', 'backend/internal/hub/store/mysql/generated/db/querier.go'],
    'generate-sqlc-worker': ['backend/internal/worker/generated/db/querier.go'],
    'embed-frontend': ['backend/internal/hub/generated/frontend/embed.go', 'backend/internal/hub/generated/frontend/public/index.html', 'backend/internal/hub/generated/frontend/public/app.js'],
    'embed-skills': ['backend/internal/skills/generated/catalog/embed.go', 'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md'],
    'build-backend': [
      platform.os === 'windows'
        ? 'leapmux.exe'
        : 'leapmux',
    ],
    'build-backend-docker': ['leapmux'],
    // The build also writes Nitro's server bundle inside node_modules, which install-frontend-deps must not claim.
    'build-frontend': ['frontend/.output/public/index.html', 'frontend/.output/public/app.js', 'frontend/node_modules/.nitro/vite/services/ssr/index.js'],
    'prepare-site-diagrams': [
      SITE_MERMAID_BUNDLE,
      'site/assets/css/generated/diagram-palette.css',
      'site/data/generated/mermaid_diagrams.json',
    ],
    'site': ['site/public/index.html'],
    // The manifest of the newest releases. The production script reads GitHub, and the fixture
    // writes the release that FIXTURE_RELEASE states, so that a test can publish a new one.
    'generate-site-release-manifest': ['site/data/release.json'],
  }
  // These are producer outputs, independent of the Taskfile's expected-output patterns.
  // Desktop packaging creates only the selected platform's artifacts.
  const selected = platforms.find(entry => entry.os === platform.os && entry.arch === platform.arch)
  if (selected) {
    const { sidecar, bundle } = platformOutputs(selected)
    outputs['build-desktop-sidecar'] = [`desktop/go/bin/${sidecar}`]
    outputs[`build-desktop-${platform.os}`] = bundle
  }
  outputs['generate-desktop-icons'] = [
    ...ALL_ICON_FILES,
    ICO_FILE,
    ...TRAY_ICON_FILES.map(icon => icon.name),
  ]
    .map(file => `desktop/rust/icons/${file}`)
  outputs['prepare-dmg-tools'] = ['frontend/node_modules/macos-alias/build/Release/volume.node']
  for (const [name, task] of Object.entries(config.tasks)) {
    for (const key of [
      'BUF_CONTEXT',
      'GO_CONTEXT',
      'JS_CONTEXT',
      'RUST_CONTEXT',
      'SDK_CONTEXT',
    ]) {
      if (task.vars?.[key])
        task.vars[key] = `fixture-${key}`
    }
    const commands = task.cmds ?? []
    const isAction = cmd => typeof cmd === 'string'
      ? !cmd.includes('scripts/task-state.mjs')
      : !cmd.task
    const actions = commands.filter(isAction)
    const lastAction = actions.at(-1)
    task.cmds = commands.flatMap((cmd) => {
      if (!isAction(cmd))
        return [cmd]
      return cmd === lastAction
        ? [`bun fixture.mjs ${name}`]
        : []
    })
  }
  write(dir, 'Taskfile.yaml', Bun.YAML.stringify(config))
  // Resolve output paths before creating parent directories.
  // Bun 1.4 on Windows rejects recursive mkdir for "." and "..".
  write(dir, 'fixture.mjs', `
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
const outputs = ${JSON.stringify(outputs)}
const task = process.argv[2]
appendFileSync('executed', task + '\\n')
const release = task === 'generate-site-release-manifest' ? (process.env.FIXTURE_RELEASE ?? '') : ''
for (const path of outputs[task] ?? []) {
  const output = resolve(path)
  mkdirSync(dirname(output), { recursive: true })
  const icon = path === ${JSON.stringify(APPLE_TOUCH_ICON)} ? readFileSync(${JSON.stringify(SQUARE_ICON)}, 'utf8') : ''
  const diagram = path === ${JSON.stringify(SITE_MERMAID_BUNDLE)} ? readFileSync(${JSON.stringify(SITE_MERMAID_SOURCE)}, 'utf8') : ''
  writeFileSync(output, 'generated-' + task + release + icon + diagram)
}
`)
  // Keep the helper at the same relative location as the production task.
  mkdirSync(join(dir, 'scripts'), { recursive: true })
  cpSync(join(root, 'scripts/task-state.mjs'), join(dir, 'scripts/task-state.mjs'))
  for (const path of [
    'proto/leapmux/v1/agent.proto',
    'proto/leapmux/v1/scope.proto',
    'buf.yaml',
    'buf.gen.yaml',
    'contracts/wire.json',
    'NOTICE.html',
    'frontend/src/app.ts',
    SITE_MERMAID_SOURCE,
    'frontend/package.json',
    'frontend/bun.lock',
    'site/package.json',
    'site/bun.lock',
    'frontend/scripts/generate-icons.mjs',
    'icons/leapmux-icon.svg',
    SQUARE_ICON,
    'backend/main.go',
    'backend/go.mod',
    'backend/go.sum',
    'go.work',
    'backend/internal/hub/frontend.embed',
    'backend/internal/skills/catalog.embed',
    'skills/leapmux/SKILL.md',
    'backend/internal/hub/store/sqlite/db/migrations/001.sql',
    'backend/internal/worker/db/migrations/001.sql',
  ])
    write(dir, path)
  return dir
}

async function runWithEnv(dir, extraEnv, ...args) {
  return withTaskSlot(async () => {
    write(dir, 'executed', '')
    const child = Bun.spawn(['task', ...args], {
      cwd: dir,
      stdout: 'pipe',
      stderr: 'pipe',
      env: {
        ...process.env,
        ...extraEnv,
        TASK_TEMP_DIR: join(dir, '.task'),
      },
    })
    const [status, stdout, stderr] = await Promise.all([
      child.exited,
      new Response(child.stdout).text(),
      new Response(child.stderr).text(),
    ])
    expect(status, stdout + stderr).toBe(0)
    return readFileSync(join(dir, 'executed'), 'utf8').trim().split('\n').filter(Boolean)
  })
}

function run(dir, ...args) {
  return runWithEnv(dir, {}, ...args)
}

// Execute the real Go command recipes. The compiler stub writes the path passed through -o.
function useGoCommandRecipes(dir, platform) {
  const path = join(dir, 'Taskfile.yaml')
  const config = Bun.YAML.parse(readFileSync(path, 'utf8'))
  const production = platformTemplates(productionTaskfile, platform)
  for (const [target, compilerPath] of [
    ['build-backend', '../compiler.mjs'],
    ['build-desktop-sidecar', '../../compiler.mjs'],
  ]) {
    config.tasks[target].cmds = production.tasks[target].cmds.map(command =>
      typeof command === 'string'
        ? command.replace('go build', `bun ${compilerPath} ${target}`)
        : command,
    )
  }
  writeFileSync(path, Bun.YAML.stringify(config))
  write(dir, 'compiler.mjs', `
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
const [task, ...args] = process.argv.slice(2)
const index = args.indexOf('-o')
if (index < 0 || !args[index + 1]) throw new Error('The compiler needs an output path')
const output = resolve(args[index + 1])
appendFileSync(new URL('./executed', import.meta.url), task + '\\n')
mkdirSync(dirname(output), { recursive: true })
writeFileSync(output, 'compiled-' + task)
`)
}

afterAll(() => {
  for (const dir of fixtures.splice(0))
    rmSync(dir, { recursive: true, force: true })
})

describe('spinner source generation', () => {
  function spinnerFixture() {
    mkdirSync(scratch, { recursive: true })
    const dir = mkdtempSync(join(scratch, 'spinner-generation-'))
    fixtures.push(dir)
    const env = {
      ...process.env,
      RUNNER_OS: process.platform === 'win32'
        ? 'Windows'
        : process.platform === 'darwin'
          ? 'macOS'
          : 'Linux',
      HOME: join(dir, 'home with spaces'),
      USERPROFILE: join(dir, 'home with spaces'),
      TASK_TEMP_DIR: join(dir, '.task'),
    }
    const active = rootActivePath('spinners', 'spinners', env, dir)
    const source = join(dir, 'upstream')
    const content = '{"verbs":["Working"]}\n'
    gitRepository(source, {
      files: { 'spinners/default.json': content },
    })
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    const tasks = Object.fromEntries(['fetch-spinners', 'generate-spinners'].map(name => [name, config.tasks[name]]))
    // Replace only the remote. Task still checks and executes the production recipes.
    tasks['fetch-spinners'].cmds = tasks['fetch-spinners'].cmds.map(command => command.replace('https://github.com/AlexPl292/awesome-claude-spinners', pathToFileURL(source).href))
    write(dir, 'Taskfile.yaml', Bun.YAML.stringify({
      version: '3',
      method: 'checksum',
      vars: {
        SPINNERS_CACHE_DIR: dirname(active),
      },
      tasks,
    }))
    for (const file of ['task-state.mjs', 'sync-generated.mjs']) {
      mkdirSync(join(dir, 'scripts'), { recursive: true })
      cpSync(join(root, 'scripts', file), join(dir, 'scripts', file))
    }
    write(dir, 'versions.env', '')
    const key = cacheKey('spinners', { week: '2026-W45' }, env)
    const generate = () => spawnSync('task', ['generate-spinners'], { cwd: dir, env, encoding: 'utf8' })
    return {
      dir,
      env,
      active,
      source,
      content,
      key,
      generate,
    }
  }

  it.each(['missing', 'empty', 'non-json'])('recovers a writer miss with %s sources', async (state) => {
    const { dir, env, active, content, key, generate } = spinnerFixture()
    await activateCacheSnapshot({
      kind: 'spinners',
      key,
      writer: true,
      workspace: dir,
      env,
    })
    if (state === 'missing')
      rmSync(active, { recursive: true })
    if (state === 'non-json')
      writeFiles(dir, { [join(active, 'README.md')]: 'Incomplete source tree' })
    const result = generate()
    expect(result.status, result.stdout + result.stderr).toBe(0)
    expect(readFileSync(join(dir, 'frontend/src/spinners/default.json'), 'utf8')).toBe(content)
    const prepared = await prepareCacheSnapshot({
      kind: 'spinners',
      key,
      workspace: dir,
      env,
    })
    expect(prepared.result).toBe('ready')
    expect(readFileSync(join(rootPayloadPath('spinners', 'spinners', env, dir), 'default.json'), 'utf8')).toBe(content)
  })

  it('uses a restored source-only snapshot without a repository or a reachable remote', async () => {
    const { dir, env, active, source, content, key, generate } = spinnerFixture()
    writeFiles(dir, { [join(rootPayloadPath('spinners', 'spinners', env, dir), 'default.json')]: content })
    await activateCacheSnapshot({
      kind: 'spinners',
      key,
      matchedKey: key,
      writer: true,
      workspace: dir,
      env,
    })
    rmSync(source, { recursive: true })
    expect(existsSync(join(dirname(active), '.git'))).toBe(false)
    const result = generate()
    expect(result.status, result.stdout + result.stderr).toBe(0)
    expect(readFileSync(join(dir, 'frontend/src/spinners/default.json'), 'utf8')).toBe(content)
  })

  it('preserves generated files when downloading the missing sources fails', async () => {
    const { dir, env, source, key, generate } = spinnerFixture()
    await activateCacheSnapshot({
      kind: 'spinners',
      key,
      writer: true,
      workspace: dir,
      env,
    })
    rmSync(source, { recursive: true })
    write(dir, 'frontend/src/spinners/previous.json', 'previous output')
    const result = generate()
    expect(result.status).not.toBe(0)
    expect(readFileSync(join(dir, 'frontend/src/spinners/previous.json'), 'utf8')).toBe('previous output')
  })
})

describe('Task tool contexts', () => {
  it('restricts tool probes to tasks that use each context', () => {
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    for (const [context, commandPattern] of [
      ['GO_CONTEXT', /^go env /],
      ['JS_CONTEXT', /^bun --version /],
    ]) {
      expect(config.vars[context]).toBeUndefined()
      const command = config.vars[`${context}_COMMAND`]
      expect(command).toMatch(commandPattern)
      const consumers = Object.entries(config.tasks)
        .filter(([, task]) => JSON.stringify(task).includes(`.${context}`))
      expect(consumers.length).toBeGreaterThan(0)
      const definitions = Object.entries(config.tasks)
        .filter(([, task]) => task.vars?.[context])
        .map(([taskName]) => taskName)
      expect(definitions).toEqual(consumers.map(([taskName]) => taskName))
      for (const [taskName, task] of consumers)
        expect(task.vars?.[context], taskName).toEqual({ sh: command })
    }
  })

  it('keys Renovate native output by its selected Node runtime', () => {
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    const task = config.tasks['build-renovate-re2']
    expect(task.vars.BUN_CONTEXT.sh).toBe('bun --version')
    expect(task.vars.RENOVATE_NODE_CONTEXT.sh).toBe('{{.RENOVATE_NODE | default "node"}} --version')
    expect(task.vars.CACHE_CONTEXT).toContain('.RENOVATE_NODE_CONTEXT')
    expect(task.vars.CACHE_CONTEXT).not.toContain('.JS_CONTEXT')
    expect(JSON.stringify(task.cmds)).toContain('.RENOVATE_NODE')
  })

  it('tracks only the stable macOS alias native module output', () => {
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    expect(config.tasks['prepare-dmg-tools'].vars.OUTPUTS).toEqual([
      'frontend/node_modules/macos-alias/build/Release/volume.node',
    ])
  })

  it('excludes the macOS alias build directory from installed frontend outputs', () => {
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    expect(config.tasks['install-frontend-deps'].vars.OUTPUTS).toContainEqual({
      exclude: 'frontend/node_modules/macos-alias/build/**/*',
    })
  })

  it('excludes Python bytecode generated inside the installed node-gyp package', () => {
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    expect(config.tasks['install-frontend-deps'].vars.OUTPUTS).toContainEqual({
      exclude: 'frontend/node_modules/node-gyp/**/__pycache__/**/*',
    })
  })
})

describe.concurrent('task build cache', () => {
  it('keeps the macOS build cached when node-gyp writes hidden dependency files', async () => {
    const platform = platforms.find(({ os, arch }) => os === 'darwin' && arch === 'arm64')
    const dir = fixture(platform)
    await run(dir, 'build')
    write(dir, 'frontend/node_modules/macos-alias/build/Release/.deps/Release/obj.target/volume/src/volume.o.d')
    expect(await run(dir, 'build')).toEqual([])
  })

  it.each(platforms)('reuses a complete $os/$arch build without other platforms\' files', async (platform) => {
    const dir = fixture(platform)
    useGoCommandRecipes(dir, platform)
    const first = await run(dir, 'build')
    expect(first).toContain(`build-desktop-${platform.os}`)
    for (const other of ['darwin', 'linux', 'windows'].filter(os => os !== platform.os))
      expect(first).not.toContain(`build-desktop-${other}`)
    expect(first.includes('prepare-dmg-tools')).toBe(platform.os === 'darwin')
    expect(existsSync(join(dir, platform.os === 'windows'
      ? 'leapmux'
      : 'leapmux.exe'))).toBe(false)
    for (const optional of [
      'frontend/.npmrc',
      'frontend/bunfig.toml',
      'desktop/rust/rust-toolchain.toml',
      '.cargo/config.toml',
    ])
      expect(existsSync(join(dir, optional))).toBe(false)
    expect(await run(dir, 'build')).toEqual([])
  })

  it.each(platforms)('repairs each missing $os/$arch artifact and then returns to a cached build', async (platform) => {
    const dir = fixture(platform)
    useGoCommandRecipes(dir, platform)
    const { sidecar, bundle } = platformOutputs(platform)
    await run(dir, 'build')
    const artifacts = [
      {
        path: platform.os === 'windows'
          ? 'leapmux.exe'
          : 'leapmux',
        task: 'build-backend',
      },
      { path: `desktop/go/bin/${sidecar}`, task: 'build-desktop-sidecar' },
      ...bundle.map(path => ({ path, task: `build-desktop-${platform.os}` })),
    ]
    for (const { path, task } of artifacts) {
      rmSync(join(dir, path))
      expect(await run(dir, 'build'), path).toContain(task)
      expect(existsSync(join(dir, path))).toBe(true)
      expect(await run(dir, 'build'), path).toEqual([])
    }
  })

  it('ignores a consistently absent optional source but detects its creation and removal', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    expect(await run(dir, 'build-frontend')).toEqual([])
    write(dir, 'frontend/.npmrc', '# Optional package-manager configuration\n')
    expect(await run(dir, 'build-frontend')).toContain('build-frontend')
    expect(await run(dir, 'build-frontend')).toEqual([])
    rmSync(join(dir, 'frontend/.npmrc'))
    expect(await run(dir, 'build-frontend')).toContain('build-frontend')
    expect(await run(dir, 'build-frontend')).toEqual([])
  })

  it.each([
    'frontend/node_modules/macos-alias/build/Release/.deps/Release/obj.target/volume/src/volume.o.d',
    'frontend/node_modules/node-gyp/gyp/pylib/gyp/__pycache__/MSVSUtil.cpython-315.pyc',
    'frontend/node_modules/.nitro/vite/services/ssr/index.js',
    'frontend/node_modules/.vitest-cache/629580bea917285efd8a9d8aab80fc81222b2073',
  ])('ignores %s, which a later task writes, but still repairs changed dependencies', async (generated) => {
    const dir = fixture()
    expect(await run(dir, 'install-frontend-deps')).toEqual(['install-frontend-deps'])
    write(dir, generated, '{}')
    expect(await run(dir, 'install-frontend-deps')).toEqual([])
    write(dir, generated, '{"module":"generated"}')
    expect(await run(dir, 'install-frontend-deps')).toEqual([])
    rmSync(join(dir, generated))
    expect(await run(dir, 'install-frontend-deps')).toEqual([])
    write(dir, 'frontend/node_modules/package/index.js', 'changed dependency')
    expect(await run(dir, 'install-frontend-deps')).toEqual(['install-frontend-deps'])
    expect(readFileSync(join(dir, 'frontend/node_modules/package/index.js'), 'utf8')).toBe('generated-install-frontend-deps')
    expect(await run(dir, 'install-frontend-deps')).toEqual([])
  })

  it.each([
    'generate-sqlc-hub',
    'generate-sqlc-worker',
    'build-backend',
    'build-backend-docker',
    'build-desktop-sidecar',
    'lint-backend',
    'lint-backend-cross-os',
    'lint-desktop',
    'lint-desktop-cross-os',
  ])('checks every Go workspace manifest for %s', async (target) => {
    const dir = fixture()
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const task = config.tasks[target]
    // Isolate this task's input check from its prerequisite producers.
    task.deps = []
    task.generates = []
    task.vars = { ...task.vars, RUST_CONTEXT: 'rust-test', OUTPUTS: [] }
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(await run(dir, target)).toEqual([target])
    expect(await run(dir, target)).toEqual([])
    for (const input of [
      'go.work',
      'go.work.sum',
      'backend/go.mod',
      'backend/go.sum',
      'desktop/go/go.mod',
      'desktop/go/go.sum',
      ...GO_TOOL_MODULES.flatMap(file => [
        file,
        file.replace('go.mod', 'go.sum'),
      ]),
      'scripts/go-tools.mjs',
      'scripts/run-go-tool.mjs',
    ]) {
      write(dir, input, 'changed workspace manifest')
      expect(await run(dir, target), input).toEqual([target])
    }
  })

  it('does no work on the second run or after a timestamp-only change', async () => {
    const dir = fixture()
    expect(await run(dir, 'build-frontend')).toContain('build-frontend')
    expect(await run(dir, 'build-frontend')).toEqual([])
    utimesSync(join(dir, 'frontend/src/app.ts'), new Date(0), new Date(0))
    expect(await run(dir, 'build-frontend')).toEqual([])
  })

  it('checks upstream contract changes before accepting the frontend cache', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    await run(dir, 'build-frontend')
    appendFileSync(join(dir, 'contracts/wire.json'), 'changed')
    expect(await run(dir, 'build-frontend')).toContain('generate-contracts')
  })

  it('repairs a deleted generated file when other outputs remain', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    await run(dir, 'build-frontend')
    rmSync(join(dir, 'frontend/.output/public/app.js'))
    expect(await run(dir, 'build-frontend')).toContain('build-frontend')
    expect(existsSync(join(dir, 'frontend/.output/public/app.js'))).toBe(true)
  })

  it.each([
    'LEAPMUX_DEV=1',
    'NODE_ENV=development',
  ])('invalidates build-frontend on changed frontend build option: %s', async (option) => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    expect(await run(dir, 'build-frontend', option)).toContain('build-frontend')
    expect(await run(dir, 'build-frontend', option)).toEqual([])
    expect(await run(dir, 'build-frontend')).toContain('build-frontend')
  })

  it.each([
    'VERSION=2.0.0',
    'COMMIT_HASH=def456',
    'COMMIT_TIME=2026-02-01T00:00:00Z',
    'BRANCH=feature',
    'BUILD_TIME=explicit',
  ])('keeps build-frontend cached when only Go build metadata changes: %s', async (option) => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    expect(await run(dir, 'build-frontend', option)).toEqual([])
  })

  it.each([
    'VERSION=2.0.0',
    'COMMIT_HASH=def456',
    'BRANCH=feature',
    'BUILD_TIME=explicit',
  ])('invalidates build-backend on changed build metadata: %s', async (option) => {
    const dir = fixture()
    await run(dir, 'build-backend')
    expect(await run(dir, 'build-backend', option)).toContain('build-backend')
    expect(await run(dir, 'build-backend', option)).toEqual([])
    expect(await run(dir, 'build-backend')).toContain('build-backend')
  })

  it('does not rebuild frontend assets for a test-only edit', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    write(dir, 'frontend/src/app.test.ts', 'test change')
    write(dir, 'frontend/tests/e2e/example.spec.ts', 'browser test change')
    expect(await run(dir, 'build-frontend')).toEqual([])
  })

  // The site task reads the newest releases before each build. That task has no sources, so it
  // runs each time, and the site itself stays up to date while the releases stay the same.
  const MANIFEST = 'generate-site-release-manifest'
  const FIRST_SITE_BUILD = [
    MANIFEST,
    'install-frontend-deps',
    'generate-frontend-icons',
    'prepare-site-diagrams',
    'validate-json',
    'install-site-deps',
    'site',
  ]

  async function expectFirstSiteBuild(dir, extraEnv = {}) {
    const executed = await runWithEnv(dir, extraEnv, 'site')
    // Manifest, icon generation, and diagram preparation are independent dependencies of the site.
    expect(executed.toSorted()).toEqual(FIRST_SITE_BUILD.toSorted())
    expect(executed.indexOf('install-frontend-deps')).toBeLessThan(executed.indexOf('generate-frontend-icons'))
    expect(executed.indexOf('generate-frontend-icons')).toBeLessThan(executed.indexOf('site'))
    expect(executed.indexOf('install-frontend-deps')).toBeLessThan(executed.indexOf('prepare-site-diagrams'))
    expect(executed.indexOf('prepare-site-diagrams')).toBeLessThan(executed.indexOf('site'))
    expect(executed.indexOf(MANIFEST)).toBeLessThan(executed.indexOf('site'))
  }

  it('propagates site Mermaid widget edits to prepare-site-diagrams and site without rebuilding build-frontend', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    await run(dir, 'build-frontend')
    expect(await run(dir, 'build-frontend')).toEqual([])

    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const before = readFileSync(bundle, 'utf8')
    appendFileSync(join(dir, SITE_MERMAID_SOURCE), '\n// updated widget\n')

    const executed = await run(dir, 'site')
    expect(executed.toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams', 'site'].toSorted())
    expect(executed.indexOf('prepare-site-diagrams')).toBeLessThan(executed.indexOf('site'))
    expect(readFileSync(bundle, 'utf8')).not.toBe(before)
    expect(await run(dir, 'build-frontend')).toEqual([])
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('repairs a missing generated Mermaid bundle without rebuilding site when its bytes match', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const before = readFileSync(bundle, 'utf8')
    rmSync(bundle)

    expect((await run(dir, 'site')).toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(readFileSync(bundle, 'utf8')).toBe(before)
  })

  it('ignores test-only edits under frontend/src/site for prepare-site-diagrams and site', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    write(dir, 'frontend/src/site/mermaidCard.test.ts', 'test change')
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('invalidates prepare-site-diagrams and site on clipboardCore.ts edits even with identical diagram bytes, and invalidates prepare-site-diagrams on rovingFocus.ts and shallowEqual.ts edits', async () => {
    const dir = fixture()
    write(dir, 'frontend/src/lib/clipboardCore.ts', 'export const copy = 1\n')
    write(dir, 'frontend/src/lib/rovingFocus.ts', 'export const focus = 1\n')
    write(dir, 'frontend/src/lib/shallowEqual.ts', 'export const equal = 1\n')
    await expectFirstSiteBuild(dir)
    expect(await run(dir, 'site')).toEqual([MANIFEST])

    // Editing clipboardCore.ts leaves fixture prepare-site-diagrams bytes identical, yet both prepare-site-diagrams and site must run.
    const bundle = join(dir, SITE_MERMAID_BUNDLE)
    const bundleBefore = readFileSync(bundle, 'utf8')
    write(dir, 'frontend/src/lib/clipboardCore.ts', 'export const copy = 2\n')
    const afterClipboard = await run(dir, 'site')
    expect(afterClipboard.toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams', 'site'].toSorted())
    expect(afterClipboard.indexOf('prepare-site-diagrams')).toBeLessThan(afterClipboard.indexOf('site'))
    expect(readFileSync(bundle, 'utf8')).toBe(bundleBefore)
    expect(await run(dir, 'site')).toEqual([MANIFEST])

    // Editing rovingFocus.ts invalidates prepare-site-diagrams.
    write(dir, 'frontend/src/lib/rovingFocus.ts', 'export const focus = 2\n')
    expect((await run(dir, 'site')).toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(await run(dir, 'site')).toEqual([MANIFEST])

    // Editing shallowEqual.ts invalidates prepare-site-diagrams.
    write(dir, 'frontend/src/lib/shallowEqual.ts', 'export const equal = 2\n')
    expect((await run(dir, 'site')).toSorted()).toEqual([MANIFEST, 'prepare-site-diagrams'].toSorted())
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('removes only the four generated site directories via clean-site, keeps tracked siblings, and invalidates the next task site', async () => {
    expect(productionTaskfile.tasks.clean.cmds).toContainEqual({ task: 'clean-site' })

    const dir = fixture()
    const trackedSiblings = [
      'site/assets/css/custom.css',
      'site/assets/js/site-media.js',
      'site/data/home.yaml',
      'site/content/docs/page.md',
    ]
    for (const file of trackedSiblings)
      write(dir, file, `tracked:${file}`)

    // Run the real clean-site commands from production Taskfile.yaml inside the fixture.
    // Patch Taskfile.yaml and write tracked siblings BEFORE the first build so clean-site
    // itself — not the sibling edits — is what invalidates prepare-site-diagrams and site.
    const taskfilePath = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(taskfilePath, 'utf8'))
    config.tasks['clean-site'].cmds = productionTaskfile.tasks['clean-site'].cmds
    writeFileSync(taskfilePath, Bun.YAML.stringify(config))

    await expectFirstSiteBuild(dir)
    expect(await run(dir, 'site')).toEqual([MANIFEST])

    await run(dir, 'clean-site')

    for (const removed of [
      'site/public',
      'site/assets/js/generated',
      'site/assets/css/generated',
      'site/data/generated',
    ])
      expect(existsSync(join(dir, removed)), removed).toBe(false)

    for (const file of trackedSiblings)
      expect(readFileSync(join(dir, file), 'utf8'), file).toBe(`tracked:${file}`)

    // With .task/ still intact, task site must rebuild both prepare-site-diagrams and site.
    const rebuilt = await run(dir, 'site')
    expect(rebuilt).toContain('prepare-site-diagrams')
    expect(rebuilt).toContain('site')
    expect(rebuilt.indexOf('prepare-site-diagrams')).toBeLessThan(rebuilt.indexOf('site'))
  })

  it('rebuilds the site when the source of the Apple touch icon changes', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    const icon = join(dir, APPLE_TOUCH_ICON)
    const before = readFileSync(icon, 'utf8')
    appendFileSync(join(dir, SQUARE_ICON), 'changed icon')

    const executed = await run(dir, 'site')
    expect(executed.toSorted()).toEqual([MANIFEST, 'generate-frontend-icons', 'site'].toSorted())
    expect(executed.indexOf('generate-frontend-icons')).toBeLessThan(executed.indexOf('site'))
    expect(readFileSync(icon, 'utf8')).not.toBe(before)
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('repairs a missing Apple touch icon without rebuilding the site when its bytes match', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    const icon = join(dir, APPLE_TOUCH_ICON)
    const before = readFileSync(icon, 'utf8')
    rmSync(icon)

    expect((await run(dir, 'site')).toSorted()).toEqual([MANIFEST, 'generate-frontend-icons'].toSorted())
    expect(readFileSync(icon, 'utf8')).toBe(before)
  })

  it('rebuilds the site after its Hugo environment changes', async () => {
    const dir = fixture()
    const first = { HUGO_BASEURL: 'https://first.example/' }
    const second = { HUGO_BASEURL: 'https://second.example/' }
    await expectFirstSiteBuild(dir, first)
    expect(await runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    expect(await runWithEnv(dir, second, 'site')).toEqual([MANIFEST, 'site'])
    expect(await runWithEnv(dir, second, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site and validates a changed provider matrix', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    expect(await run(dir, 'site')).toEqual([MANIFEST])
    write(dir, 'frontend/tests/e2e/feature-matrix/checklist.json', '{"changed":true}')
    expect(await run(dir, 'site')).toEqual([MANIFEST, 'validate-json', 'site'])
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site when the provider roster contract changes', async () => {
    const dir = fixture()
    await expectFirstSiteBuild(dir)
    expect(await run(dir, 'site')).toEqual([MANIFEST])
    write(dir, 'contracts/providers.json', '{"changed":true}')
    expect(await run(dir, 'site')).toEqual([MANIFEST, 'validate-json', 'site'])
    expect(await run(dir, 'site')).toEqual([MANIFEST])
  })

  it('rebuilds the site when a new release changes the manifest, and not while the releases stay the same', async () => {
    const dir = fixture()
    const first = { FIXTURE_RELEASE: 'prerelease-20261129-005600' }
    const second = { FIXTURE_RELEASE: 'prerelease-20261130-091500' }
    await expectFirstSiteBuild(dir, first)
    // The manifest task writes the same bytes again, so the site keeps its build.
    expect(await runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    expect(await runWithEnv(dir, first, 'site')).toEqual([MANIFEST])
    // The download links of the built site would now lead to an older release.
    expect(await runWithEnv(dir, second, 'site')).toEqual([MANIFEST, 'site'])
    expect(await runWithEnv(dir, second, 'site')).toEqual([MANIFEST])
  })

  it('detects content changes with an unchanged timestamp and source additions and deletions', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    write(dir, 'frontend/src/app.ts', 'different bytes')
    utimesSync(join(dir, 'frontend/src/app.ts'), new Date(0), new Date(0))
    expect(await run(dir, 'build-frontend')).toEqual(['build-frontend'])
    write(dir, 'frontend/src/new.ts')
    expect(await run(dir, 'build-frontend')).toEqual(['build-frontend'])
    rmSync(join(dir, 'frontend/src/new.ts'))
    expect(await run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('repairs upstream outputs without rebuilding a consumer of identical bytes', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    rmSync(join(dir, 'frontend/src/generated/contracts/wire.ts'))
    expect(await run(dir, 'build-frontend')).toEqual(['generate-contracts'])
    expect(existsSync(join(dir, 'frontend/src/generated/contracts/wire.ts'))).toBe(true)
  })

  it('ignores an unrelated task edit but rebuilds after its own recipe changes', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    config.tasks.site.cmds.push('echo unrelated')
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(await run(dir, 'build-frontend')).toEqual([])
    config.tasks['build-frontend'].env = { BUILD_OPTION: 'changed' }
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(await run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('rebuilds the backend after a migration changes but ignores a test-only edit', async () => {
    const dir = fixture()
    expect(await run(dir, 'build-backend')).toContain('build-backend')
    expect(await run(dir, 'build-backend')).toEqual([])
    write(dir, 'backend/main_test.go', 'test edit')
    expect(await run(dir, 'build-backend')).toEqual([])
    write(dir, 'backend/internal/hub/store/sqlite/db/migrations/001.sql', 'changed SQL')
    expect(await run(dir, 'build-backend')).toEqual(['generate-sqlc-hub', 'build-backend'])
  })

  it('rechecks the host binary after a Docker build', async () => {
    const dir = fixture()
    await run(dir, 'build-backend')
    await run(dir, 'build-backend-docker')
    expect(await run(dir, 'build-backend')).toEqual(hostPlatform.os === 'windows'
      ? []
      : ['build-backend'])
  })

  it.each([
    'build-backend',
    'build-backend-docker',
    'lint-backend',
    'lint-backend-cross-os',
  ])('invalidates %s when a CLI embed changes', async (target) => {
    const dir = fixture()
    const guide = 'backend/internal/cli/control/cmd/guide/agent-guide.md'
    const completion = 'backend/cmd/leapmux/completion_elvish.elv'
    const nushellCompletion = 'backend/cmd/leapmux/completion_nushell.nu'
    write(dir, guide, 'original guide')
    write(dir, completion, '# original completion')
    write(dir, nushellCompletion, '# original Nushell completion')
    expect(await run(dir, target)).toContain(target)
    expect(await run(dir, target)).toEqual([])
    write(dir, guide, 'revised guide')
    expect(await run(dir, target)).toEqual([target])
    write(dir, completion, '# revised completion')
    expect(await run(dir, target)).toEqual([target])
    write(dir, nushellCompletion, '# revised Nushell completion')
    expect(await run(dir, target)).toEqual([target])
  })

  it.each([
    'build-backend',
    'build-backend-docker',
    'lint-backend',
    'lint-backend-cross-os',
    'build-desktop-sidecar',
  ])('re-embeds skills and invalidates %s when a skill source changes', async (target) => {
    const dir = fixture()
    cpSync(join(root, 'scripts/sync-generated.mjs'), join(dir, 'scripts/sync-generated.mjs'))
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    config.tasks['embed-skills'].cmds = productionTaskfile.tasks['embed-skills'].cmds
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'versions.env', '')
    write(dir, 'backend/internal/skills/catalog.embed', 'package catalog\n\nimport "embed"\n\n//go:embed files\nvar FS embed.FS\n')
    write(dir, 'skills/leapmux/SKILL.md', '# original skill\n')
    expect(await run(dir, target)).toContain(target)
    expect(readFileSync(join(dir, 'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md'), 'utf8')).toBe('# original skill\n')
    expect(await run(dir, target)).toEqual([])
    write(dir, 'skills/leapmux/SKILL.md', '# revised skill\n')
    expect(await run(dir, target)).toEqual([target])
    expect(readFileSync(join(dir, 'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md'), 'utf8')).toBe('# revised skill\n')
    expect(await run(dir, target)).toEqual([])
    write(dir, 'backend/internal/skills/catalog.embed', 'package catalog\n\nimport "embed"\n\n// Revised comment\n//go:embed files\nvar FS embed.FS\n')
    expect(await run(dir, target)).toEqual([target])
    expect(await run(dir, target)).toEqual([])
  })

  it('exports the Docker target and CGO options to the Go compiler', async () => {
    const dir = fixture()
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const dockerBuild = productionTaskfile.tasks['build-backend-docker'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('go build'))
    const task = config.tasks['build-backend-docker']
    task.cmds = task.cmds.map(cmd => cmd === 'bun fixture.mjs build-backend-docker'
      ? dockerBuild.replace('go build', 'bun record-env.mjs')
      : cmd)
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'backend/record-env.mjs', `
import { writeFileSync } from 'node:fs'
const { CGO_ENABLED, GOOS, GOARCH } = process.env
writeFileSync('observed.json', JSON.stringify({ CGO_ENABLED, GOOS, GOARCH }))
writeFileSync('../leapmux', 'docker')
`)
    await run(dir, 'build-backend-docker')
    expect(JSON.parse(readFileSync(join(dir, 'backend/observed.json'), 'utf8'))).toEqual({ CGO_ENABLED: '0', GOOS: 'linux', GOARCH: 'amd64' })
  })

  it('detects a source rename even when its content stays the same', async () => {
    const dir = fixture()
    await run(dir, 'build-frontend')
    renameSync(join(dir, 'frontend/src/app.ts'), join(dir, 'frontend/src/moved.ts'))
    expect(await run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('passes build metadata as data through build-backend', async () => {
    const dir = fixture()
    await run(dir, 'build-backend')
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const command = productionTaskfile.tasks['build-backend'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('go build'))
    config.tasks['build-backend'].cmds = config.tasks['build-backend'].cmds.map(cmd =>
      cmd === 'bun fixture.mjs build-backend'
        ? command.replace('go build', 'bun metadata.mjs')
        : cmd,
    )
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'backend/metadata.mjs', `
import { writeFileSync } from 'node:fs'
writeFileSync('metadata-result', JSON.stringify({ args: process.argv.slice(2) }))
`)
    const branch = 'literal$((1+2))$(>injected)'
    await run(dir, 'build-backend', `BRANCH=${branch}`)
    expect(existsSync(join(dir, 'backend', 'injected'))).toBe(false)
    const result = JSON.parse(readFileSync(join(dir, 'backend', 'metadata-result'), 'utf8'))
    expect(result.args.join(' ')).toContain(branch)
  })

  it.each(['missing', 'modified'])('repairs a %s registry dependency file with the real package manager', async (damage) => {
    const dir = fixture()
    const configPath = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(configPath, 'utf8'))
    config.tasks['install-frontend-deps'].cmds = productionTaskfile.tasks['install-frontend-deps'].cmds
    writeFileSync(configPath, Bun.YAML.stringify(config))
    write(dir, 'package/package.json', JSON.stringify({ name: 'cache-fixture', version: '1.0.0' }))
    write(dir, 'package/index.js', 'export const value = 42')
    const archive = join(dir, 'dependency.tgz')
    const pack = spawnSync(process.execPath, [
      'pm',
      'pack',
      '--ignore-scripts',
      '--filename',
      archive,
    ], {
      cwd: join(dir, 'package'),
      encoding: 'utf8',
    })
    expect(pack.status, pack.stdout + pack.stderr).toBe(0)
    const tarball = readFileSync(archive)
    const shasum = createHash('sha1').update(tarball).digest('hex')
    const registry = Bun.serve({
      hostname: '127.0.0.1',
      port: 0,
      fetch(request) {
        if (new URL(request.url).pathname.endsWith('.tgz'))
          return new Response(tarball)
        return Response.json({
          'name': 'cache-fixture',
          'dist-tags': { latest: '1.0.0' },
          'versions': {
            '1.0.0': {
              name: 'cache-fixture',
              version: '1.0.0',
              dist: { shasum, tarball: new URL('dependency.tgz', request.url).href },
            },
          },
        })
      },
    })
    async function execute(command, args, cwd) {
      const child = Bun.spawn([command, ...args], {
        cwd,
        stdout: 'pipe',
        stderr: 'pipe',
        env: {
          ...process.env,
          TASK_TEMP_DIR: join(dir, '.task'),
          BUN_INSTALL_CACHE_DIR: join(dir, 'package-cache'),
        },
      })
      const [code, out, err] = await Promise.all([
        child.exited,
        new Response(child.stdout).text(),
        new Response(child.stderr).text(),
      ])
      expect(code, out + err).toBe(0)
    }
    try {
      write(dir, 'frontend/package.json', JSON.stringify({
        private: true,
        dependencies: { 'cache-fixture': '1.0.0' },
      }))
      write(dir, 'frontend/.npmrc', `registry=${registry.url.href}`)
      rmSync(join(dir, 'frontend/bun.lock'))
      await execute(process.execPath, ['install', '--lockfile-only'], join(dir, 'frontend'))
      await execute('task', ['install-frontend-deps'], dir)
      const installed = join(dir, 'frontend/node_modules/cache-fixture/index.js')
      if (damage === 'missing') {
        rmSync(installed)
      }
      else {
        // Replace the inode so the test cannot modify the package cache through a hard link.
        write(dir, 'replacement', 'broken')
        renameSync(join(dir, 'replacement'), installed)
      }
      await execute('task', ['install-frontend-deps'], dir)
      expect(readFileSync(installed, 'utf8')).toBe('export const value = 42')
    }
    finally {
      registry.stop(true)
    }
  })
})
