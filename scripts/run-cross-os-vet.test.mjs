import { EventEmitter } from 'node:events'
import { PassThrough } from 'node:stream'
import { describe, expect, it } from 'bun:test'
import { runCrossOSVet } from './run-cross-os-vet.mjs'

function fakeSpawn(behaviors) {
  const started = []
  const spawnProcess = (cmd, args, options) => {
    const goos = options.env.GOOS
    started.push({ cmd, args, cwd: options.cwd, goos })
    const child = new EventEmitter()
    child.stdout = new PassThrough()
    child.stderr = new PassThrough()
    const behavior = behaviors[goos] ?? { status: 0, stderr: '' }
    queueMicrotask(() => {
      if (behavior.error) {
        child.emit('error', new Error(behavior.error))
        return
      }
      if (behavior.stdout)
        child.stdout.write(behavior.stdout)
      if (behavior.stderr)
        child.stderr.write(behavior.stderr)
      child.stdout.end()
      child.stderr.end()
      child.emit('close', behavior.status, null)
    })
    return child
  }
  return { spawnProcess, started }
}

function captureStream() {
  let text = ''
  return {
    stream: {
      write(chunk) {
        text += String(chunk)
        return true
      },
    },
    text: () => text,
  }
}

describe('runCrossOSVet', () => {
  it('runs go vet concurrently across every requested GOOS and succeeds when all pass', async () => {
    const { spawnProcess, started } = fakeSpawn({})
    const out = captureStream()
    const err = captureStream()
    const code = await runCrossOSVet('backend', ['windows', 'linux', 'darwin'], {
      cwd: '/repo',
      spawnProcess,
      stdout: out.stream,
      stderr: err.stream,
    })
    expect(code).toBe(0)
    expect(started.map(entry => entry.goos)).toEqual(['windows', 'linux', 'darwin'])
    for (const entry of started) {
      expect(entry.cmd).toBe('go')
      expect(entry.args).toEqual(['vet', './...'])
      expect(entry.cwd).toBe('/repo/backend')
    }
    expect(err.text()).toBe('')
  })

  it('reports every failing GOOS cleanly without losing sibling output', async () => {
    const { spawnProcess } = fakeSpawn({
      windows: { status: 1, stderr: 'win_test.go:10: undefined: unixOnly\n' },
      linux: { status: 0 },
      darwin: { status: 2, stderr: 'mac.go:5: bad call\n' },
    })
    const out = captureStream()
    const err = captureStream()
    const code = await runCrossOSVet('desktop/go', ['windows', 'linux', 'darwin'], {
      cwd: '/repo',
      spawnProcess,
      stdout: out.stream,
      stderr: err.stream,
    })
    expect(code).not.toBe(0)
    expect(err.text()).toContain('GOOS=windows go vet ./... failed (exit 1):')
    expect(err.text()).toContain('win_test.go:10: undefined: unixOnly')
    expect(err.text()).toContain('GOOS=darwin go vet ./... failed (exit 2):')
    expect(err.text()).toContain('mac.go:5: bad call')
    expect(err.text()).not.toContain('GOOS=linux')
  })

  it('rejects missing module dir, empty OS list, or unknown GOOS values', async () => {
    await expect(runCrossOSVet('', ['linux'])).rejects.toThrow('Usage:')
    await expect(runCrossOSVet('backend', [])).rejects.toThrow('At least one GOOS target')
    await expect(runCrossOSVet('backend', ['plan9'])).rejects.toThrow('Unsupported GOOS target: plan9')
  })
})
