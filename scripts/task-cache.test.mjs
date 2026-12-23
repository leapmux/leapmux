import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { appendFileSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, utimesSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it } from 'bun:test'
import { cacheKey, rootActivePath, rootPayloadPath } from './cache-policy.mjs'
import { activateCacheSnapshot, prepareCacheSnapshot } from './cache-snapshot.mjs'
import { createTaskCacheFixtures, platforms, productionTaskfile, root, run, scratch, write } from './task-cache-test-support.mjs'
import { gitRepository, writeFiles } from './test-support.mjs'

const { fixture, track, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

describe('spinner source generation', () => {
  function spinnerFixture() {
    mkdirSync(scratch, { recursive: true })
    const dir = track(mkdtempSync(join(scratch, 'spinner-generation-')))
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

describe('pricing catalog source generation', () => {
  function pricingFixture() {
    mkdirSync(scratch, { recursive: true })
    const dir = track(mkdtempSync(join(scratch, 'pricing-generation-')))
    const upstreamPath = join(dir, 'upstream-litellm.json')
    const upstreamContent = JSON.stringify({
      'claude-opus-4-6': {
        mode: 'chat',
        input_cost_per_token: 0.000005,
        cache_read_input_token_cost: 5e-7,
        cache_creation_input_token_cost: 0.00000625,
        output_cost_per_token: 0.000025,
      },
    })
    writeFileSync(upstreamPath, upstreamContent)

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
      PRICING_CATALOG_URL: pathToFileURL(upstreamPath).href,
    }
    const active = rootActivePath('pricing-catalog', 'sources', env, dir)
    const config = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
    const tasks = Object.fromEntries(['fetch-pricing-catalog', 'generate-pricing-catalog'].map(name => [name, config.tasks[name]]))
    write(dir, 'Taskfile.yaml', Bun.YAML.stringify({
      version: '3',
      method: 'checksum',
      vars: {
        PRICING_CACHE_DIR: dirname(active),
      },
      tasks,
    }))
    for (const file of [
      'task-state.mjs',
      'sync-generated.mjs',
      'fetch-pricing-catalog.mjs',
      'generate-pricing-catalog.mjs',
    ]) {
      mkdirSync(join(dir, 'scripts'), { recursive: true })
      cpSync(join(root, 'scripts', file), join(dir, 'scripts', file))
    }
    mkdirSync(join(dir, 'backend/internal/worker/usage'), { recursive: true })
    cpSync(
      join(root, 'backend/internal/worker/usage/pricing_catalog_baseline.json'),
      join(dir, 'backend/internal/worker/usage/pricing_catalog_baseline.json'),
    )
    write(dir, 'versions.env', '')
    const key = cacheKey('pricing-catalog', { week: '2026-W45' }, env)
    const generate = () => spawnSync('task', ['generate-pricing-catalog'], { cwd: dir, env, encoding: 'utf8' })
    return {
      dir,
      env,
      active,
      upstreamPath,
      upstreamContent,
      key,
      generate,
    }
  }

  it.each(['missing', 'empty', 'zero-byte'])('recovers a writer miss with %s sources', async (state) => {
    const { dir, env, active, upstreamContent, key, generate } = pricingFixture()
    await activateCacheSnapshot({
      kind: 'pricing-catalog',
      key,
      writer: true,
      workspace: dir,
      env,
    })
    if (state === 'missing')
      rmSync(active, { recursive: true })
    if (state === 'zero-byte')
      writeFiles(dir, { [join(active, 'litellm_model_prices.json')]: '' })
    const result = generate()
    expect(result.status, result.stdout + result.stderr).toBe(0)
    const generated = JSON.parse(readFileSync(join(dir, 'backend/internal/worker/usage/generated/pricing_catalog.json'), 'utf8'))
    expect(generated.models['claude-opus-4-6'].inputUsdPerMtokMicros).toBe(5_000_000)
    expect(generated.models['gpt-5.4-codex'].inputUsdPerMtokMicros).toBe(2_500_000)
    const prepared = await prepareCacheSnapshot({
      kind: 'pricing-catalog',
      key,
      workspace: dir,
      env,
    })
    expect(prepared.result).toBe('ready')
    expect(readFileSync(join(rootPayloadPath('pricing-catalog', 'sources', env, dir), 'litellm_model_prices.json'), 'utf8')).toBe(upstreamContent)
  })

  it('uses a restored source-only snapshot without a reachable remote', async () => {
    const { dir, env, upstreamPath, upstreamContent, key, generate } = pricingFixture()
    writeFiles(dir, { [join(rootPayloadPath('pricing-catalog', 'sources', env, dir), 'litellm_model_prices.json')]: upstreamContent })
    await activateCacheSnapshot({
      kind: 'pricing-catalog',
      key,
      matchedKey: key,
      writer: true,
      workspace: dir,
      env,
    })
    rmSync(upstreamPath)
    const result = generate()
    expect(result.status, result.stdout + result.stderr).toBe(0)
    const generated = JSON.parse(readFileSync(join(dir, 'backend/internal/worker/usage/generated/pricing_catalog.json'), 'utf8'))
    expect(generated.models['claude-opus-4-6'].inputUsdPerMtokMicros).toBe(5_000_000)
  })

  it('preserves generated files when downloading the missing sources fails', async () => {
    const { dir, env, upstreamPath, key, generate } = pricingFixture()
    await activateCacheSnapshot({
      kind: 'pricing-catalog',
      key,
      writer: true,
      workspace: dir,
      env,
    })
    rmSync(upstreamPath)
    write(dir, 'backend/internal/worker/usage/generated/pricing_catalog.json', 'previous output')
    const result = generate()
    expect(result.status).not.toBe(0)
    expect(readFileSync(join(dir, 'backend/internal/worker/usage/generated/pricing_catalog.json'), 'utf8')).toBe('previous output')
  })
})

describe('Task tool contexts', () => {
  it('restricts tool probes to tasks that use each context', () => {
    const config = productionTaskfile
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
    const task = productionTaskfile.tasks['build-renovate-re2']
    expect(task.vars.BUN_CONTEXT.sh).toBe('bun --version')
    expect(task.vars.RENOVATE_NODE_CONTEXT.sh).toBe('{{.RENOVATE_NODE | default "node"}} --version')
    expect(task.vars.CACHE_CONTEXT).toContain('.RENOVATE_NODE_CONTEXT')
    expect(task.vars.CACHE_CONTEXT).not.toContain('.JS_CONTEXT')
    expect(JSON.stringify(task.cmds)).toContain('.RENOVATE_NODE')
  })

  it('tracks only the stable macOS alias native module output', () => {
    expect(productionTaskfile.tasks['prepare-dmg-tools'].vars.OUTPUTS).toEqual([
      'frontend/node_modules/macos-alias/build/Release/volume.node',
    ])
  })

  it('excludes the macOS alias build directory from installed frontend outputs', () => {
    expect(productionTaskfile.tasks['install-frontend-deps'].vars.OUTPUTS).toContainEqual({
      exclude: 'frontend/node_modules/macos-alias/build/**/*',
    })
  })

  it('excludes Python bytecode generated inside the installed node-gyp package', () => {
    expect(productionTaskfile.tasks['install-frontend-deps'].vars.OUTPUTS).toContainEqual({
      exclude: 'frontend/node_modules/node-gyp/**/__pycache__/**/*',
    })
  })
})

describe('task build cache', () => {
  it('keeps the macOS build cached when node-gyp writes hidden dependency files', () => {
    const platform = platforms.find(({ os, arch }) => os === 'darwin' && arch === 'arm64')
    const dir = fixture(platform)
    run(dir, 'build')
    write(dir, 'frontend/node_modules/macos-alias/build/Release/.deps/Release/obj.target/volume/src/volume.o.d')
    expect(run(dir, 'build')).toEqual([])
  })

  it('ignores a consistently absent optional source but detects its creation and removal', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    expect(run(dir, 'build-frontend')).toEqual([])
    write(dir, 'frontend/.npmrc', '# Optional package-manager configuration\n')
    expect(run(dir, 'build-frontend')).toContain('build-frontend')
    expect(run(dir, 'build-frontend')).toEqual([])
    rmSync(join(dir, 'frontend/.npmrc'))
    expect(run(dir, 'build-frontend')).toContain('build-frontend')
    expect(run(dir, 'build-frontend')).toEqual([])
  })

  it.each([
    'frontend/node_modules/macos-alias/build/Release/.deps/Release/obj.target/volume/src/volume.o.d',
    'frontend/node_modules/node-gyp/gyp/pylib/gyp/__pycache__/MSVSUtil.cpython-315.pyc',
    'frontend/node_modules/.nitro/vite/services/ssr/index.js',
    'frontend/node_modules/.vitest-cache/629580bea917285efd8a9d8aab80fc81222b2073',
  ])('ignores %s, which a later task writes, but still repairs changed dependencies', (generated) => {
    const dir = fixture()
    expect(run(dir, 'install-frontend-deps')).toEqual(['install-frontend-deps'])
    write(dir, generated, '{}')
    expect(run(dir, 'install-frontend-deps')).toEqual([])
    write(dir, generated, '{"module":"generated"}')
    expect(run(dir, 'install-frontend-deps')).toEqual([])
    rmSync(join(dir, generated))
    expect(run(dir, 'install-frontend-deps')).toEqual([])
    write(dir, 'frontend/node_modules/package/index.js', 'changed dependency')
    expect(run(dir, 'install-frontend-deps')).toEqual(['install-frontend-deps'])
    expect(readFileSync(join(dir, 'frontend/node_modules/package/index.js'), 'utf8')).toBe('generated-install-frontend-deps')
    expect(run(dir, 'install-frontend-deps')).toEqual([])
  })

  it('does no work on the second run or after a timestamp-only change', () => {
    const dir = fixture()
    expect(run(dir, 'build-frontend')).toContain('build-frontend')
    expect(run(dir, 'build-frontend')).toEqual([])
    utimesSync(join(dir, 'frontend/src/app.ts'), new Date(0), new Date(0))
    expect(run(dir, 'build-frontend')).toEqual([])
  })

  it('checks upstream contract changes before accepting the frontend cache', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    run(dir, 'build-frontend')
    appendFileSync(join(dir, 'contracts/wire.json'), 'changed')
    expect(run(dir, 'build-frontend')).toContain('generate-contracts')
  })

  it('repairs a deleted generated file when other outputs remain', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    run(dir, 'build-frontend')
    rmSync(join(dir, 'frontend/.output/public/app.js'))
    expect(run(dir, 'build-frontend')).toContain('build-frontend')
    expect(existsSync(join(dir, 'frontend/.output/public/app.js'))).toBe(true)
  })

  it.each([
    'LEAPMUX_DEV=1',
    'NODE_ENV=development',
    'COMPRESS_ASSETS=true',
    'TEST_HOOKS=true',
  ])('invalidates build-frontend on changed frontend build option: %s', (option) => {
    const dir = fixture()
    run(dir, 'build-frontend')
    expect(run(dir, 'build-frontend', option)).toContain('build-frontend')
    expect(run(dir, 'build-frontend', option)).toEqual([])
    expect(run(dir, 'build-frontend')).toContain('build-frontend')
  })

  it.each([
    'VERSION=2.0.0',
    'COMMIT_HASH=def456',
    'COMMIT_TIME=2026-02-01T00:00:00Z',
    'BRANCH=feature',
    'BUILD_TIME=explicit',
  ])('keeps build-frontend cached when only Go build metadata changes: %s', (option) => {
    const dir = fixture()
    run(dir, 'build-frontend')
    expect(run(dir, 'build-frontend', option)).toEqual([])
  })

  it('does not rebuild frontend assets for a test-only edit', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    write(dir, 'frontend/src/app.test.ts', 'test change')
    write(dir, 'frontend/tests/e2e/example.spec.ts', 'browser test change')
    expect(run(dir, 'build-frontend')).toEqual([])
  })

  it('detects content changes with an unchanged timestamp and source additions and deletions', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    write(dir, 'frontend/src/app.ts', 'different bytes')
    utimesSync(join(dir, 'frontend/src/app.ts'), new Date(0), new Date(0))
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
    write(dir, 'frontend/src/new.ts')
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
    rmSync(join(dir, 'frontend/src/new.ts'))
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('rebuilds the frontend when only a provider icon changes', () => {
    const dir = fixture()
    const icon = 'icons/agents/hermes.svg'
    write(dir, icon, '<svg/>')
    run(dir, 'build-frontend')
    write(dir, icon, '<svg><path d="M0 0h1"/></svg>')
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('regenerates the provider display order when the website matrix changes', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    write(dir, 'frontend/tests/e2e/feature-matrix/checklist.json', '{"changed":true}')
    expect(run(dir, 'build-frontend')).toEqual(['generate-contracts'])
  })

  it('repairs upstream outputs without rebuilding a consumer of identical bytes', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    rmSync(join(dir, 'frontend/src/generated/contracts/wire.ts'))
    expect(run(dir, 'build-frontend')).toEqual(['generate-contracts'])
    expect(existsSync(join(dir, 'frontend/src/generated/contracts/wire.ts'))).toBe(true)
  })

  it('ignores an unrelated task edit but rebuilds after its own recipe changes', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    config.tasks.site.cmds.push('echo unrelated')
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(run(dir, 'build-frontend')).toEqual([])
    config.tasks['build-frontend'].env = { BUILD_OPTION: 'changed' }
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
  })

  it('detects a source rename even when its content stays the same', () => {
    const dir = fixture()
    run(dir, 'build-frontend')
    renameSync(join(dir, 'frontend/src/app.ts'), join(dir, 'frontend/src/moved.ts'))
    expect(run(dir, 'build-frontend')).toEqual(['build-frontend'])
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
