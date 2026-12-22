import { spawnSync } from 'node:child_process'
import { mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { CORE_BACKEND_TEST_PACKAGES, orderGoTestPackages, PRIORITY_GO_TEST_PACKAGES, REPOSITORY_TEST_INPUTS, repositoryInputEnv, runGoTool, selectBackendTestShard, SERVICE_BACKEND_TEST_PACKAGE } from './run-go-tool.mjs'
import { scratchDirectories } from './test-support.mjs'

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

function fixture(results = []) {
  const calls = []
  return {
    calls,
    run: (command, args, options) => {
      calls.push({ command, args, options })
      return results.shift() ?? { status: 0, stdout: '' }
    },
  }
}

const host = {
  status: 0,
  stdout: JSON.stringify({ GOHOSTOS: 'linux', GOHOSTARCH: 'arm64', GOROOT: '/go root' }),
}
const built = { status: 0, stdout: '/cache with spaces/tool\n' }

describe('repositoryInputEnv', () => {
  function repository() {
    const root = scratch.create('repository inputs')
    for (const args of [
      ['init', '--quiet'],
      ['config', 'core.fsmonitor', 'false'],
      ['config', 'gc.auto', '0'],
    ])
      expect(spawnSync('git', args, { cwd: root }).status).toBe(0)
    writeFileSync(join(root, '.gitignore'), 'site/content/ignored.md\n')
    for (const [path, content] of [
      ['site/content/page.md', 'one'],
      ['skills/a/SKILL.md', 'skill'],
    ]) {
      mkdirSync(join(root, path, '..'), { recursive: true })
      writeFileSync(join(root, path), content)
    }
    return root
  }

  it('changes the checksum of the directory that changed, and of no other one', () => {
    const root = repository()
    const before = repositoryInputEnv(root)
    expect(Object.keys(before)).toHaveLength(Object.keys(REPOSITORY_TEST_INPUTS).length + 1)
    expect(repositoryInputEnv(root)).toEqual(before)

    writeFileSync(join(root, 'site/content/page.md'), 'two')
    const edited = repositoryInputEnv(root)
    expect(edited).toEqual({ ...before, LEAPMUX_TEST_INPUT_SITE: edited.LEAPMUX_TEST_INPUT_SITE })
    expect(edited.LEAPMUX_TEST_INPUT_SITE).not.toBe(before.LEAPMUX_TEST_INPUT_SITE)

    writeFileSync(join(root, 'site/content/ignored.md'), 'x')
    writeFileSync(join(root, 'site/hugo.yaml'), 'x')
    expect(repositoryInputEnv(root)).toEqual(edited)
  })

  it('notices a new, a renamed, and a deleted file', () => {
    const root = repository()
    expect(spawnSync('git', ['add', '--all'], { cwd: root }).status).toBe(0)
    const site = () => repositoryInputEnv(root).LEAPMUX_TEST_INPUT_SITE
    const seen = [
      site(),
    ]
    writeFileSync(join(root, 'site/content/new.md'), 'new')
    seen.push(site())
    renameSync(join(root, 'site/content/new.md'), join(root, 'site/content/renamed.md'))
    seen.push(site())
    rmSync(join(root, 'site/content/page.md'))
    seen.push(site())
    expect(new Set(seen).size).toBe(4)
  })

  it('sets nothing without Git, so that no test refuses a missing checksum', () => {
    expect(repositoryInputEnv('/absent', () => ({ status: 128, stdout: '' }))).toEqual({})
    expect(repositoryInputEnv('/absent', () => ({
      error: new Error('ENOENT'),
    }))).toEqual({})
  })

  it('reaches only the processes that run Go tests', () => {
    for (const [tool, expected] of [
      ['gotestsum', 'sum'],
      ['golangci-lint', undefined],
    ]) {
      const context = fixture([
        host,
        built,
        { status: 0 },
      ])
      expect(runGoTool(tool, ['run'], {
        env: { PATH: '/bin' },
        run: context.run,
        inputs: () => ({ LEAPMUX_TEST_INPUT_SITE: 'sum' }),
      })).toBe(0)
      expect(context.calls.at(-1).options.env.LEAPMUX_TEST_INPUT_SITE).toBe(expected)
    }
  })
})

describe('runGoTool', () => {
  it.each([0, 1])('writes a Go JUnit report for exit code %i', (exitCode) => {
    const fails = exitCode !== 0
    const cwd = scratch.create('go junit report')
    const reports = join(cwd, 'reports')
    mkdirSync(reports)
    writeFileSync(join(cwd, 'go.mod'), 'module example.com/reports\ngo 1.27.0\n')
    writeFileSync(join(cwd, 'fixture_test.go'), `package reports\nimport "testing"\nfunc TestFixture(t *testing.T) { ${fails ? 't.Fatal("fixture failure")' : ''} }\n`)
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { ...process.env, GOWORK: 'off', LEAPMUX_TEST_RESULTS_DIR: reports },
      run: (command, args, options) => spawnSync(command, args, { ...options, stdio: 'pipe' }),
    })).toBe(fails ? 1 : 0)
    const files = readdirSync(reports)
    expect(files).toHaveLength(1)
    const report = readFileSync(join(reports, files[0]), 'utf8')
    expect(report).toContain('TestFixture')
    expect(report).toContain(`failures="${fails ? 1 : 0}"`)
  })

  it('keeps the report filename short for a long module directory', () => {
    const reports = scratch.create('long-module-report')
    const context = fixture([
      host,
      built,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', './...'], {
      cwd: join(reports, 'x'.repeat(240)),
      env: { LEAPMUX_TEST_RESULTS_DIR: reports },
      run: context.run,
    })).toBe(0)
    const args = context.calls[2].args
    expect(basename(args[args.indexOf('--junitfile') + 1]).length).toBeLessThanOrEqual(80)
  })
  it('builds a real tool outside an unusable application workspace and runs it in the caller directory', () => {
    const checkout = scratch.create('isolated tool with spaces')
    const toolDirectory = resolve(checkout, 'tools/gotestsum')
    const cwd = resolve(checkout, 'staging')
    mkdirSync(toolDirectory, { recursive: true })
    mkdirSync(cwd)
    writeFileSync(resolve(checkout, 'go.work'), 'this is not a valid workspace\n')
    const goEnv = resolve(checkout, 'go.env')
    writeFileSync(goEnv, 'GOFLAGS=-modfile=missing-persisted.mod\n')
    const version = /^go (.+)$/m.exec(readFileSync(resolve(import.meta.dirname, '../go.work'), 'utf8'))[1]
    writeFileSync(resolve(toolDirectory, 'go.mod'), `module example.com/gotestsum\ngo ${version}\ntool example.com/gotestsum\n`)
    writeFileSync(resolve(toolDirectory, 'main.go'), `package main
import ("encoding/json"; "os")
func main() {
  cwd, err := os.Getwd(); if err != nil { panic(err) }
  if err := json.NewEncoder(os.Stdout).Encode([]any{cwd, os.Args[1:], os.Getenv("GOWORK"), os.Getenv("GOFLAGS")}); err != nil { panic(err) }
}
`)
    const env = {
      ...process.env,
      LEAPMUX_TEST_RESULTS_DIR: undefined,
      GOENV: goEnv,
      GOWORK: resolve(checkout, 'go.work'),
      GOFLAGS: '-modfile=missing.mod',
      GOPROXY: 'off',
      GOTOOLCHAIN: 'local',
      GOOS: process.platform === 'win32'
        ? 'linux'
        : 'windows',
      GOARCH: 'amd64',
    }
    let output
    const status = runGoTool('gotestsum', ['space here', '$(literal)'], {
      checkout,
      cwd,
      env,
      run: (command, args, options) => {
        const result = spawnSync(command, args, {
          ...options,
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        })
        if (command !== 'go')
          output = result.stdout
        expect(result.error, result.stderr).toBeUndefined()
        expect(result.status, result.stderr).toBe(0)
        return result
      },
    })
    expect(status).toBe(0)
    expect(JSON.parse(output)).toEqual([
      cwd,
      ['space here', '$(literal)'],
      env.GOWORK,
      env.GOFLAGS,
    ])
  })

  it('keeps each tool in its own module outside the application workspace', () => {
    const root = resolve(import.meta.dirname, '..')
    const workspace = readFileSync(resolve(root, 'go.work'), 'utf8')
    for (const file of GO_TOOL_MODULES) {
      const module = readFileSync(resolve(root, file), 'utf8')
      expect(module.match(/^tool /gm)).toHaveLength(1)
      expect(workspace).not.toContain(file.replace('/go.mod', ''))
    }
    for (const file of ['backend/go.mod', 'desktop/go/go.mod'])
      expect(readFileSync(resolve(root, file), 'utf8')).not.toMatch(/^tool /m)
  })
  it('isolates compilation and preserves the caller context and literal arguments during execution', () => {
    const context = fixture([
      host,
      built,
      { status: 7 },
    ])
    const env = {
      GOWORK: '/app/go.work',
      GOOS: 'windows',
      GOARCH: 'amd64',
      GOFLAGS: '-modfile=app.mod',
      PATH: '/bin',
      TOKEN: 'kept',
    }
    expect(runGoTool('sqlc', ['generate', 'a b', '$(literal)'], {
      checkout: '/checkout',
      cwd: '/staging directory',
      env,
      run: context.run,
    })).toBe(7)
    expect(context.calls[0].options.cwd).toBe(resolve('/checkout/tools/sqlc'))
    expect(context.calls[0].options.env.GOWORK).toBe('off')
    expect(context.calls[1].args).toEqual(['tool', '-n', 'sqlc'])
    expect(context.calls[1].options.env).toMatchObject({
      GOWORK: 'off',
      GOOS: 'linux',
      GOARCH: 'arm64',
      GOFLAGS: '-mod=readonly -trimpath',
    })
    expect(context.calls[2]).toEqual({
      command: '/cache with spaces/tool',
      args: ['generate', 'a b', '$(literal)'],
      options: {
        cwd: '/staging directory',
        env: { ...env, PATH: `${join('/go root', 'bin')}${delimiter}/bin` },
        stdio: 'inherit',
      },
    })
    expect(env.PATH).toBe('/bin')
  })

  it('rejects missing and unknown tools before starting Go', () => {
    const context = fixture()
    for (const name of [undefined, '', '../sqlc', 'unknown'])
      expect(() => runGoTool(name, [], { run: context.run })).toThrow('Unknown Go tool')
    expect(context.calls).toHaveLength(0)
  })

  it('stops after host discovery or compilation fails', () => {
    for (const results of [
      [
        { status: 3 },
      ],
      [
        host,
        { status: 4 },
      ],
    ]) {
      const expectedCalls = results.length
      const expectedStatus = results.at(-1).status
      const context = fixture([...results])
      expect(runGoTool('gotestsum', [], { run: context.run })).toBe(expectedStatus)
      expect(context.calls).toHaveLength(expectedCalls)
    }
  })

  it('reports spawn failures and signal termination at every stage', () => {
    for (const prefix of [
      [],
      [host],
      [host, built],
    ]) {
      expect(() => runGoTool('gotestsum', [], { run: fixture([
        ...prefix,
        {
          error: new Error('spawn failed'),
        },
      ]).run })).toThrow('spawn failed')
      expect(runGoTool('gotestsum', [], { run: fixture([
        ...prefix,
        { status: null, signal: 'SIGTERM' },
      ]).run })).toBe(143)
    }
  })

  it('rejects absent or malformed executable paths', () => {
    for (const stdout of ['', 'relative/tool', '/first\n/second']) {
      expect(() => runGoTool('sqlc', [], { run: fixture([
        host,
        { status: 0, stdout },
      ]).run })).toThrow('invalid executable path')
    }
  })

  it('orders slow backend packages ahead of alphabetical order', () => {
    expect(orderGoTestPackages([
      './alpha',
      './solo',
      './cmd/leapmux',
      './zeta',
      './internal/worker/service',
    ])).toEqual([
      './internal/worker/service',
      './cmd/leapmux',
      './solo',
      './alpha',
      './zeta',
    ])
  })

  it('expands backend ./... with slow packages first for gotestsum', () => {
    const cwd = scratch.create('backend-module')
    writeFileSync(join(cwd, 'go.mod'), 'module github.com/leapmux/leapmux\ngo 1.27.0\n')
    const listed = {
      status: 0,
      stdout: [
        'github.com/leapmux/leapmux',
        'github.com/leapmux/leapmux/alpha',
        'github.com/leapmux/leapmux/cmd/leapmux',
        'github.com/leapmux/leapmux/internal/worker/service',
      ].join('\n'),
    }
    const context = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', [
      '--format',
      'pkgname',
      '--',
      '-vet=off',
      './...',
    ], {
      cwd,
      env: { PATH: '/bin' },
      run: context.run,
    })).toBe(0)
    expect(context.calls[2].command).toBe('go')
    expect(context.calls[2].args).toEqual(['list', './...'])
    expect(context.calls[3].args).toEqual([
      '--format',
      'pkgname',
      '--',
      '-vet=off',
      './internal/worker/service',
      './cmd/leapmux',
      '.',
      './alpha',
    ])
    expect(PRIORITY_GO_TEST_PACKAGES[0]).toBe('./internal/worker/service')
  })

  it('falls back to ./... when go list fails', () => {
    const cwd = scratch.create('backend-module-list-fail')
    writeFileSync(join(cwd, 'go.mod'), 'module github.com/leapmux/leapmux\ngo 1.27.0\n')
    const context = fixture([
      host,
      built,
      { status: 1, stdout: '' },
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', './...'], {
      cwd,
      env: { PATH: '/bin' },
      run: context.run,
    })).toBe(0)
    expect(context.calls[3].args).toEqual(['--', './...'])
  })

  it('partitions backend packages cleanly across core, heavy, backend, and service shards without loss or overlap', () => {
    const all = [
      '.',
      './alpha',
      './cmd/leapmux',
      './internal/cli/control/cmd',
      './internal/worker/browser',
      './internal/worker/service',
    ]
    const core = selectBackendTestShard(all, 'core')
    const heavy = selectBackendTestShard(all, 'heavy')
    const backend = selectBackendTestShard(all, 'backend')
    const service = selectBackendTestShard(all, 'service')
    expect(core).toEqual(CORE_BACKEND_TEST_PACKAGES)
    expect(service).toEqual([SERVICE_BACKEND_TEST_PACKAGE])
    expect(backend).toEqual([
      '.',
      './alpha',
      './internal/cli/control/cmd',
    ])
    expect(heavy).toEqual([
      '.',
      './alpha',
      './internal/cli/control/cmd',
      './internal/worker/service',
    ])
    expect([
      ...core,
      ...heavy,
    ].sort()).toEqual([...all].sort())
    expect([
      ...core,
      ...backend,
      ...service,
    ].sort()).toEqual([...all].sort())
    expect(core.filter(pkg => heavy.includes(pkg))).toEqual([])
    expect(backend.filter(pkg => service.includes(pkg))).toEqual([])
    expect(() => selectBackendTestShard(all, 'unknown')).toThrow('Unknown backend test shard')
    expect(() => selectBackendTestShard(['./alpha'], 'core')).toThrow('missing package')
    expect(CORE_BACKEND_TEST_PACKAGES).toEqual([
      './cmd/leapmux',
      './internal/worker/browser',
    ])
    const backendDir = resolve(import.meta.dirname, '..', 'backend')
    for (const pkg of [
      ...CORE_BACKEND_TEST_PACKAGES,
      SERVICE_BACKEND_TEST_PACKAGE,
    ])
      expect(readdirSync(resolve(backendDir, pkg)).some(file => file.endsWith('_test.go')), pkg).toBe(true)
  })

  it('applies LEAPMUX_BACKEND_TEST_SHARD when expanding backend ./... and fails if listing fails', () => {
    const cwd = scratch.create('backend-module-shard')
    writeFileSync(join(cwd, 'go.mod'), 'module github.com/leapmux/leapmux\ngo 1.27.0\n')
    const listed = {
      status: 0,
      stdout: [
        'github.com/leapmux/leapmux',
        'github.com/leapmux/leapmux/alpha',
        'github.com/leapmux/leapmux/cmd/leapmux',
        'github.com/leapmux/leapmux/internal/cli/control/cmd',
        'github.com/leapmux/leapmux/internal/worker/browser',
        'github.com/leapmux/leapmux/internal/worker/service',
      ].join('\n'),
    }
    const coreCtx = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'core' },
      run: coreCtx.run,
    })).toBe(0)
    expect(coreCtx.calls[3].args).toEqual([
      '--',
      '-vet=off',
      './cmd/leapmux',
      './internal/worker/browser',
    ])

    const heavyCtx = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'heavy' },
      run: heavyCtx.run,
    })).toBe(0)
    expect(heavyCtx.calls[3].args).toEqual([
      '--',
      '-vet=off',
      './internal/worker/service',
      './internal/cli/control/cmd',
      '.',
      './alpha',
    ])

    const backendCtx = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'backend' },
      run: backendCtx.run,
    })).toBe(0)
    expect(backendCtx.calls[3].args).toEqual([
      '--',
      '-vet=off',
      './internal/cli/control/cmd',
      '.',
      './alpha',
    ])

    const serviceCtx = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'service' },
      run: serviceCtx.run,
    })).toBe(0)
    expect(serviceCtx.calls[3].args).toEqual([
      '--',
      '-vet=off',
      './internal/worker/service',
    ])

    const failCtx = fixture([
      host,
      built,
      { status: 1, stdout: '' },
    ])
    expect(() => runGoTool('gotestsum', ['--', './...'], {
      cwd,
      env: { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'heavy' },
      run: failCtx.run,
    })).toThrow('Failed to list backend packages for shard "heavy"')
  })
})
