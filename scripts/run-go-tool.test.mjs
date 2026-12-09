import { spawnSync } from 'node:child_process'
import { mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { orderGoTestPackages, PRIORITY_GO_TEST_PACKAGES, runGoTool } from './run-go-tool.mjs'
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
      platform: 'linux',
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

  it('adds -parallel=8 on Windows when expanding backend ./... without an explicit -parallel flag', () => {
    const cwd = scratch.create('backend-module-win32')
    writeFileSync(join(cwd, 'go.mod'), 'module github.com/leapmux/leapmux\ngo 1.27.0\n')
    const listed = {
      status: 0,
      stdout: 'github.com/leapmux/leapmux/internal/worker/service\n',
    }
    const defaultParallel = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', ['--', '-vet=off', './...'], {
      cwd,
      env: { PATH: '/bin' },
      platform: 'win32',
      run: defaultParallel.run,
    })).toBe(0)
    expect(defaultParallel.calls[3].args).toEqual([
      '--',
      '-parallel=8',
      '-vet=off',
      './internal/worker/service',
    ])

    const explicitParallel = fixture([
      host,
      built,
      listed,
      { status: 0 },
    ])
    expect(runGoTool('gotestsum', [
      '--',
      '-parallel=2',
      '-vet=off',
      './...',
    ], {
      cwd,
      env: { PATH: '/bin' },
      platform: 'win32',
      run: explicitParallel.run,
    })).toBe(0)
    expect(explicitParallel.calls[3].args).toEqual([
      '--',
      '-parallel=2',
      '-vet=off',
      './internal/worker/service',
    ])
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
})
