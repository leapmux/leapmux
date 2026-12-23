import type { TerminalInstance } from '~/lib/terminal'
import { describe, expect, it, vi } from 'vitest'
import { applyTerminalData } from '~/lib/terminal'
import { createTerminalResizer } from '~/lib/terminalResizer'

// A bare minimum stub that exercises the two xterm.Terminal methods
// applyTerminalData touches (write, reset), records the call order, and
// preserves the onParsed callback semantics so onParsed side effects can
// be asserted. Intentionally NOT a real xterm — the contract we care
// about is "reset before write on snapshot, write only on incremental".
function makeStubInstance(): TerminalInstance & { _log: string[] } {
  const log: string[] = []
  const terminal = {
    parser: {
      registerOscHandler: vi.fn(),
    },
    reset: vi.fn(() => { log.push('reset') }),
    write: vi.fn((data: Uint8Array, cb?: () => void) => {
      log.push(`write:${new TextDecoder().decode(data)}`)
      cb?.()
    }),
  } as any
  return {
    terminal,
    fitAddon: {
      fit: vi.fn(),
    } as any,
    serializeAddon: {
      serialize: vi.fn(() => ''),
    } as any,
    replaying: false,
    resizer: createTerminalResizer(terminal),
    webglAllowed: false,
    fontsReady: Promise.resolve(),
    // webglAddon stays absent (reads undefined), matching an instance without one.
    setConfirmLink: vi.fn(),
    dispose: vi.fn(),
    _log: log,
  }
}

describe('applyTerminalData', () => {
  it('kind=snapshot: resets xterm before writing the payload', () => {
    const inst = makeStubInstance()
    applyTerminalData(inst, {
      kind: 'snapshot',
      data: new TextEncoder().encode('snap'),
      endOffset: 4,
    })

    // The reset MUST come before the write. An implementation that
    // writes first and then resets would still pass "both were called"
    // but leave the buffer empty; asserting order pins the invariant.
    expect(inst._log).toEqual(['write:', 'reset', 'write:snap'])
  })

  it('passes only live output through the resizer, with the size of its PTY', () => {
    // Replayed output was written for an older size, so it cannot be the answer of the shell to a new one.
    const inst = makeStubInstance()
    const write = vi.spyOn(inst.resizer, 'write')
    const delta = {
      kind: 'delta',
      endOffset: 5,
      currentOffset: 0,
      ptySize: { cols: 60, rows: 20 },
    } as const
    applyTerminalData(inst, {
      ...delta,
      data: new TextEncoder().encode('older'),
      replayed: true,
    })
    expect(write).not.toHaveBeenCalled()
    applyTerminalData(inst, {
      ...delta,
      data: new TextEncoder().encode('newer'),
      replayed: false,
    })
    expect(write).toHaveBeenCalledExactlyOnceWith(new TextEncoder().encode('newer'), { cols: 60, rows: 20 }, expect.any(Function))
  })

  it('kind=delta: writes without resetting (incremental catch-up)', () => {
    const inst = makeStubInstance()
    applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('delta'),
      endOffset: 5,
      currentOffset: 0,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })

    expect(inst._log).toEqual(['write:delta'])
    expect(inst.terminal.reset).not.toHaveBeenCalled()
  })

  it('snapshot after incremental: wipes the previous state before writing the new payload', () => {
    // When an incremental event is followed by a snapshot (backend
    // decided the client had fallen behind), the snapshot's reset()
    // must fire before the write — otherwise the xterm ends up holding
    // "abc" + "xyz" instead of just "xyz".
    const inst = makeStubInstance()
    applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('abc'),
      endOffset: 3,
      currentOffset: 0,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })
    applyTerminalData(inst, {
      kind: 'snapshot',
      data: new TextEncoder().encode('xyz'),
      endOffset: 3,
    })

    expect(inst._log).toEqual([
      'write:abc',
      'write:',
      'reset',
      'write:xyz',
    ])
  })

  it('returns endOffset on incremental writes when greater than current', () => {
    const inst = makeStubInstance()
    expect(applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('a'),
      endOffset: 1,
      currentOffset: 0,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })).toBe(1)
    expect(applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('bc'),
      endOffset: 3,
      currentOffset: 1,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })).toBe(3)
  })

  it('returns endOffset on snapshot writes', () => {
    const inst = makeStubInstance()
    expect(applyTerminalData(inst, {
      kind: 'snapshot',
      data: new TextEncoder().encode('reset'),
      endOffset: 100,
    })).toBe(100)
  })

  it('does not decrease the cursor on an incremental event with a smaller end_offset', () => {
    // Defensive: single-channel delivery should be ordered, but the
    // max-guard means out-of-order or duplicate increments can't rewind
    // the resume cursor and trigger spurious snapshot replays on the
    // next resubscribe.
    const inst = makeStubInstance()
    expect(applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('late'),
      endOffset: 50,
      currentOffset: 100,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })).toBe(100)
  })

  it('snapshot returns endOffset even when smaller than current', () => {
    // A snapshot resets xterm to match exactly `endOffset`; keeping a
    // larger stale cursor would tell the backend on resubscribe that we
    // have bytes we don't, silently skipping bytes on the next catch-up.
    const inst = makeStubInstance()
    expect(applyTerminalData(inst, {
      kind: 'snapshot',
      data: new TextEncoder().encode('snap'),
      endOffset: 50,
    })).toBe(50)
  })

  it.each([
    [
      'a snapshot',
      { kind: 'snapshot' },
      true,
    ],
    [
      'a replayed delta',
      {
        kind: 'delta',
        currentOffset: 0,
        replayed: true,
        ptySize: { cols: 80, rows: 24 },
      },
      true,
    ],
    // The program that printed a query in live output still waits for the reply.
    [
      'a live delta',
      {
        kind: 'delta',
        currentOffset: 0,
        replayed: false,
        ptySize: { cols: 80, rows: 24 },
      },
      false,
    ],
  ] as const)('marks the instance as replaying while xterm parses %s: %s', (_name, payload, want) => {
    const inst = makeStubInstance()
    let duringPayload: boolean | undefined
    ;(inst.terminal.write as any).mockImplementation((data: Uint8Array, cb?: () => void) => {
      if (data.byteLength > 0)
        duringPayload = inst.replaying
      cb?.()
    })

    applyTerminalData(inst, {
      ...payload,
      data: new TextEncoder().encode('data'),
      endOffset: 4,
    })

    expect(duringPayload).toBe(want)
    expect(inst.replaying).toBe(false)
  })

  it('invokes onParsed after snapshot write completes', () => {
    const inst = makeStubInstance()
    const onParsed = vi.fn()

    applyTerminalData(inst, {
      kind: 'snapshot',
      data: new TextEncoder().encode('snap'),
      endOffset: 4,
      onParsed,
    })
    expect(onParsed).toHaveBeenCalledTimes(1)
  })

  it('invokes onParsed on incremental writes', () => {
    const inst = makeStubInstance()
    const onParsed = vi.fn()

    applyTerminalData(inst, {
      kind: 'delta',
      data: new TextEncoder().encode('delta'),
      endOffset: 5,
      currentOffset: 0,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
      onParsed,
    })
    expect(onParsed).toHaveBeenCalledTimes(1)
  })
})
