import { spawnSync } from 'node:child_process'
import { mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { orderGoTestPackages, PRIORITY_GO_TEST_PACKAGES, REPOSITORY_TEST_INPUTS, repositoryInputEnv, runGoTool, selectBackendTestShard } from './run-go-tool.mjs'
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
      ['computer/rust/src/session.rs', 'first limit'],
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

  it('invalidates the Go wire test when the companion changes its picture limit', () => {
    const root = repository()
    const before = repositoryInputEnv(root)
    writeFileSync(join(root, 'computer/rust/src/session.rs'), 'second limit')
    const after = repositoryInputEnv(root)
    expect(after.LEAPMUX_TEST_INPUT_COMPUTER).not.toBe(before.LEAPMUX_TEST_INPUT_COMPUTER)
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

  // Another go command can still write the same tool into the build cache. The program did not start then.
  it('starts a tool again while another process writes it', () => {
    const busy = { error: Object.assign(new Error('spawnSync golangci-lint ETXTBSY'), { code: 'ETXTBSY' }) }
    const waits = []
    const wait = delay => waits.push(delay)
    const context = fixture([host, built, busy, busy, { status: 3 }])
    expect(runGoTool('golangci-lint', ['run'], { run: context.run, wait })).toBe(3)
    const starts = context.calls.slice(2)
    expect(starts).toHaveLength(3)
    expect(new Set(starts.map(call => JSON.stringify(call))).size).toBe(1)
    expect(waits).toEqual([100, 200])

    // A file that stays busy is a fault.
    waits.length = 0
    const stuck = fixture([host, built, ...Array.from({ length: 20 }, () => busy)])
    expect(() => runGoTool('golangci-lint', ['run'], { run: stuck.run, wait })).toThrow('ETXTBSY')
    expect(waits).toEqual([100, 200, 400, 800, 1600, 3200])
    expect(stuck.calls).toHaveLength(2 + waits.length + 1)

    // Every other fault ends the run at once.
    waits.length = 0
    const absent = fixture([host, built, { error: Object.assign(new Error('absent'), { code: 'ENOENT' }) }])
    expect(() => runGoTool('golangci-lint', ['run'], { run: absent.run, wait })).toThrow('absent')
    expect(waits).toEqual([])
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

  const core = ['./cmd/leapmux', './internal/worker/browser']
  const slow = ['./internal/worker/service', './internal/cli/control/cmd', './internal/worker/gitutil', './internal/worker/development']
  const other = ['.', './alpha']
  const packages = [...core, ...slow, ...other]

  it('splits the Linux store tests at the package boundary without losing tests', () => {
    const store = ['./internal/hub/store', './internal/hub/store/mysql', './internal/hub/store/new/db']
    const remaining = [...packages, './internal/hub/storeopen', './internal/worker/accountstore']
    const all = [...remaining, ...store]
    expect(selectBackendTestShard(all, 'store')).toEqual({ packages: store, flags: [] })
    expect(selectBackendTestShard(all, 'non-store')).toEqual({ packages: remaining, flags: [] })
    expect(() => selectBackendTestShard(remaining, 'store')).toThrow('empty')
    expect(() => selectBackendTestShard(store, 'non-store')).toThrow('empty')
  })

  it('keeps the browser packages together and includes new packages in the backend shard', () => {
    for (const pkg of [...core, ...slow]) {
      const directory = resolve(import.meta.dirname, '..', 'backend', pkg)
      expect(readdirSync(directory).some(file => file.endsWith('_test.go')), pkg).toBe(true)
      expect(() => selectBackendTestShard(packages.filter(name => name !== pkg), 'backend')).toThrow('missing package')
    }
    expect(selectBackendTestShard(packages, 'core')).toEqual({ packages: core, flags: [] })
    expect(selectBackendTestShard(packages, 'backend')).toEqual({ packages: other, flags: [] })
    expect(selectBackendTestShard(packages, '')).toEqual({ packages, flags: [] })
  })

  it.each(['unknown', 'slow-0-of-3', 'slow-4-of-3', 'slow-1-of-0', 'slow-1-of-1001', 'slow-1-of-2x'])('rejects an invalid shard %s', (shard) => {
    expect(() => selectBackendTestShard(packages, shard)).toThrow('Unknown backend test shard')
  })

  it('runs each Go test with all its children in exactly one job on each OS', () => {
    const cwd = scratch.create('go-shards')
    const binary = join(cwd, process.platform === 'win32' ? 'fixture.exe' : 'fixture')
    const names = Array.from({ length: 24 }, (_, i) => `TestA${'界'.repeat(i)}`)
    writeFileSync(join(cwd, 'fixture_test.go'), `package fixture
import "testing"
${names.map(name => `func ${name}(t *testing.T) { t.Run("child", func(t *testing.T) {}) }`).join('\n')}
`)
    const build = spawnSync('go', ['test', '-c', '-vet=off', '-o', binary, 'fixture_test.go'], {
      cwd,
      encoding: 'utf8',
      env: { ...process.env, GOWORK: 'off' },
    })
    expect(build.status, build.stderr).toBe(0)

    const workflow = Bun.YAML.parse(readFileSync(resolve(import.meta.dirname, '../.github/workflows/ci.yaml'), 'utf8'))
    for (const os of ['macos', 'windows']) {
      const shards = workflow.jobs[os].strategy.matrix.shard
      const executed = []
      for (const shard of shards.filter(name => name.startsWith('slow-'))) {
        const selected = selectBackendTestShard(packages, shard)
        expect(selected.packages).toEqual(slow)
        // go test adds the test. prefix before it starts the binary.
        const flags = selected.flags.map(flag => flag.replace(/^-run=/, '-test.run='))
        const result = spawnSync(binary, ['-test.v', ...flags], { cwd, encoding: 'utf8' })
        expect(result.status, result.stderr).toBe(0)
        const tests = [...result.stdout.matchAll(/^=== RUN\s+(\S+)/gm)].map(match => match[1])
        expect(tests.length, shard).toBeGreaterThan(0)
        executed.push(...tests)
      }
      expect(executed.sort(), os).toEqual(names.flatMap(name => [name, `${name}/child`]).sort())
    }
  })

  it('passes the test filter before the packages and fails if listing fails', () => {
    const cwd = scratch.create('backend-module-shard')
    const modulePath = 'github.com/leapmux/leapmux'
    writeFileSync(join(cwd, 'go.mod'), `module ${modulePath}\ngo 1.27.0\n`)
    const listed = {
      status: 0,
      stdout: packages.map(pkg => modulePath + pkg.slice(1)).join('\n'),
    }
    const env = { PATH: '/bin', LEAPMUX_BACKEND_TEST_SHARD: 'slow-2-of-3' }
    const context = fixture([host, built, listed, { status: 0 }])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env,
      run: context.run,
    })).toBe(0)
    expect(context.calls[3].args).toEqual(['--', '-vet=off', '-run=^(.{3})*.{1}$', ...slow])
    const failed = fixture([host, built, { status: 1, stdout: '' }])
    expect(() => runGoTool('gotestsum', ['--', './...'], {
      cwd,
      env,
      run: failed.run,
    })).toThrow('Failed to list backend packages for shard "slow-2-of-3"')
  })
})
