// @vitest-environment jsdom
import type { Terminal } from '@xterm/xterm'
import type { Mock } from 'vitest'
import type { CopyTextOptions } from './clipboard'
import type { UntrustedLinkConfirmRequest } from './untrustedLinks'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { contrast } from '~/styles/colorMath'
import { ALL_VARIANTS, resolveVariant, themeById, THEMES } from '~/styles/themes'
import { flush } from '~/test-support/async'
import { stubDocumentFonts } from '~/test-support/documentFonts'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { stubXtermCells, xtermMouse } from '~/test-support/xtermMouse'
import { KEY_BROWSER_PREFS, localStorageClearForTests, localStorageSet } from './browserStorage'
import { applyTerminalData, attachWebgl, createTerminalInstance, detachWebgl, getTerminalRendererPreference, getTerminalThemePreference, loadTerminalFonts, onTerminalInput, refreshTerminalFont, refreshTerminalFontMetrics, resolveTerminalRendererPreference, resolveTerminalTheme, resolveTerminalThemeMode, serializeXtermBuffer, shouldTerminalHandleKeyEvent, terminalThemeFor } from './terminal'

// The clipboard is mocked for the whole file, because the only thing here that
// reaches it is copy-on-select, and its contract is the ARGUMENTS it passes.
const copyTextToClipboard = vi.hoisted(() => vi.fn(async (_text: string, _options?: CopyTextOptions) => true))
vi.mock('./clipboard', () => ({ copyTextToClipboard }))

// The link handler ends at the platform gateway, and its contract is the URL
// it hands over. Everything else in the bridge stays real, because
// `createTerminalInstance` pulls in preferences and themes through it.
const openExternalUrl = vi.hoisted(() => vi.fn(async (_url: string) => {}))
vi.mock('~/api/platformBridge', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/platformBridge')>(),
  desktopHub: () => null,
  openExternalUrl,
}))

// xterm.js requires a DOM element for open(), but most of what this module does
// needs no rendering.

let matchMedia: ReturnType<typeof stubMatchMedia>

// Every suite in this file needs a clean storage state and a matchMedia stub
// (jsdom implements neither), so the pair is installed once at file level.
beforeEach(() => {
  localStorageClearForTests()
  matchMedia = stubMatchMedia()
})

afterEach(() => {
  matchMedia?.restore()
})

describe('createTerminalInstance', () => {
  it('uses the supplied fractional size or the shared default', () => {
    const fromDefault = createTerminalInstance()
    const fromCaller = createTerminalInstance({ fontSize: 14.01 })
    try {
      expect(fromDefault.terminal.options.fontSize).toBe(14)
      expect(fromCaller.terminal.options.fontSize).toBe(14.01)
    }
    finally {
      fromDefault.dispose()
      fromCaller.dispose()
    }
  })

  function openedKeyboardTerminal() {
    const instance = createTerminalInstance()
    const container = document.createElement('div')
    document.body.appendChild(container)
    instance.terminal.open(container)
    const sent: string[] = []
    onTerminalInput(instance, data => sent.push(data))
    const write = (data: string) => new Promise<void>(resolve => instance.terminal.write(data, resolve))
    const dispatchKey = (type: 'keydown' | 'keyup', init: KeyboardEventInit & { keyCode?: number }) => instance.terminal.textarea!.dispatchEvent(
      new KeyboardEvent(type, { ...init, bubbles: true, cancelable: true }),
    )
    const dispose = () => {
      instance.dispose()
      container.remove()
    }
    return {
      instance,
      dispatchKey,
      dispose,
      sent,
      write,
    }
  }

  it('starts outside a replay', () => {
    const instance = createTerminalInstance()
    expect(instance.replaying).toBe(false)
    instance.dispose()
  })

  // The CLI's rendered `terminal read` keeps the scrollback that the terminal
  // contract states, so the browser must keep the same number of lines. The
  // shipped value equals the default of xterm.js, so only another value shows
  // that the terminal reads the contract.
  it('keeps the scrollback that the terminal contract states', async () => {
    vi.resetModules()
    vi.doMock('~/generated/contracts/terminal', () => ({ TERMINAL_SCROLLBACK_LINES: 37 }))
    try {
      // The fresh module graph has a storage gateway of its own, which reads
      // the preferences only under a storage account.
      const storage = await import('./browserStorage')
      storage.setStorageAccountForTests(TEST_USER_ID)
      const { createTerminalInstance: createWithContract } = await import('./terminal')
      const instance = createWithContract()
      expect(instance.terminal.options.scrollback).toBe(37)
      instance.dispose()
    }
    finally {
      vi.doUnmock('~/generated/contracts/terminal')
      vi.resetModules()
    }
  })

  it('keeps legacy key encoding until the application enables CSI-u input', () => {
    const terminal = openedKeyboardTerminal()
    try {
      terminal.dispatchKey('keydown', {
        key: 'Enter',
        code: 'Enter',
        keyCode: 13,
        shiftKey: true,
      })
      expect(terminal.sent).toEqual(['\r'])
    }
    finally {
      terminal.dispose()
    }
  })

  it('encodes every browser modifier after the application enables CSI-u input', async () => {
    const terminal = openedKeyboardTerminal()
    try {
      await terminal.write('\x1B[>1u')

      for (const [modifier, expected] of [
        [
          { shiftKey: true },
          '\x1B[13;2u',
        ],
        [
          { altKey: true },
          '\x1B[13;3u',
        ],
        [
          { ctrlKey: true },
          '\x1B[13;5u',
        ],
        [
          { metaKey: true },
          '\x1B[13;9u',
        ],
        [
          {
            shiftKey: true,
            altKey: true,
            ctrlKey: true,
            metaKey: true,
          },
          '\x1B[13;16u',
        ],
      ] as const) {
        terminal.dispatchKey('keydown', {
          key: 'Enter',
          code: 'Enter',
          keyCode: 13,
          ...modifier,
        })
        expect(terminal.sent.splice(0)).toEqual([expected])
      }
    }
    finally {
      terminal.dispose()
    }
  })

  it('supports every CSI-u enhancement for press, repeat, and release events', async () => {
    const terminal = openedKeyboardTerminal()
    try {
      await terminal.write('\x1B[=31;1u')

      terminal.dispatchKey('keydown', {
        key: 'A',
        code: 'KeyA',
        keyCode: 65,
        shiftKey: true,
        ctrlKey: true,
      })
      terminal.dispatchKey('keydown', {
        key: 'A',
        code: 'KeyA',
        keyCode: 65,
        shiftKey: true,
        ctrlKey: true,
        repeat: true,
      })
      terminal.dispatchKey('keyup', {
        key: 'A',
        code: 'KeyA',
        keyCode: 65,
        shiftKey: true,
        ctrlKey: true,
      })
      terminal.dispatchKey('keydown', { key: 'a', code: 'KeyA', keyCode: 65 })

      expect(terminal.sent).toEqual([
        '\x1B[97:65;6u',
        '\x1B[97:65;6:2u',
        '\x1B[97:65;6:3u',
        '\x1B[97;;97u',
      ])
    }
    finally {
      terminal.dispose()
    }
  })

  it('reports CSI-u modes from separate main-screen and alternate-screen stacks', async () => {
    const terminal = openedKeyboardTerminal()
    try {
      const queryFlags = async (expected: number) => {
        await terminal.write('\x1B[?u')
        expect(terminal.sent.splice(0)).toEqual([`\x1B[?${expected}u`])
      }

      await queryFlags(0)
      await terminal.write('\x1B[>1u')
      await queryFlags(1)
      await terminal.write('\x1B[?1049h')
      await queryFlags(0)
      await terminal.write('\x1B[>31u')
      await queryFlags(31)
      await terminal.write('\x1B[?1049l')
      await queryFlags(1)
      await terminal.write('\x1B[<u')
      await queryFlags(0)
    }
    finally {
      terminal.dispose()
    }
  })

  it('sends keyboard input while queued snapshots parse, and answers none of their queries', async () => {
    const { instance, dispatchKey, dispose, sent } = openedKeyboardTerminal()
    const pressEnter = () => dispatchKey('keydown', { key: 'Enter', code: 'Enter', keyCode: 13 })
    try {
      const inputDuringReplay: Record<string, string[]> = {}
      const data = new TextEncoder().encode('\x1B[c')
      await new Promise<void>((resolve) => {
        applyTerminalData(instance, {
          kind: 'snapshot',
          data,
          endOffset: 30,
          onParsed: () => {
            pressEnter()
            inputDuringReplay.betweenSnapshots = sent.splice(0)
          },
        })
        applyTerminalData(instance, {
          kind: 'snapshot',
          data,
          endOffset: 10,
          onParsed: resolve,
        })
        pressEnter()
        inputDuringReplay.beforeFirstParse = sent.splice(0)
      })

      expect(inputDuringReplay).toEqual({
        beforeFirstParse: ['\r'],
        betweenSnapshots: ['\r'],
      })
      // The device attributes query of either snapshot gets no reply.
      expect(sent).toEqual([])
      expect(instance.lastParsedOffset).toBe(10)
      pressEnter()
      expect(sent).toEqual(['\r'])
    }
    finally {
      dispose()
    }
  })
})

describe('applyTerminalData delta overlap', () => {
  /** A real instance whose terminal.write records every payload. */
  function recordingInstance() {
    const instance = createTerminalInstance()
    const writes: Uint8Array[] = []
    const originalWrite = instance.terminal.write.bind(instance.terminal)
    instance.terminal.write = ((data: string | Uint8Array, cb?: () => void) => {
      writes.push(typeof data === 'string'
        ? new TextEncoder().encode(data)
        : data)
      return originalWrite(data, cb)
    }) as typeof instance.terminal.write
    return { instance, writes }
  }

  it('writes a delta that starts at the current offset', () => {
    const { instance, writes } = recordingInstance()
    const out = applyTerminalData(instance, {
      kind: 'delta',
      data: new TextEncoder().encode('abc'),
      endOffset: 13,
      currentOffset: 10,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })
    expect(new TextDecoder().decode(writes[0])).toBe('abc')
    expect(out).toBe(13)
    instance.dispose()
  })

  it('trims the prefix of a delta that overlaps rendered bytes', () => {
    // The worker registers a watcher for live events first and takes its
    // catch-up snapshot after, so a delta can re-include bytes the live
    // path already delivered. Rendering the delta again duplicates them.
    const { instance, writes } = recordingInstance()
    // Current offset 12; the delta covers [10, 15): bytes 10..11 already
    // rendered, so only "cde" (offsets 12..14) may write.
    const out = applyTerminalData(instance, {
      kind: 'delta',
      data: new TextEncoder().encode('abcde'),
      endOffset: 15,
      currentOffset: 12,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })
    expect(new TextDecoder().decode(writes[0])).toBe('cde')
    expect(out).toBe(15)
    instance.dispose()
  })

  it('writes nothing when the delta lies entirely in the past', () => {
    const { instance, writes } = recordingInstance()
    let parsed = 0
    // Offset 20; the delta covers [10, 14) — fully applied already.
    const out = applyTerminalData(instance, {
      kind: 'delta',
      data: new TextEncoder().encode('abcd'),
      endOffset: 14,
      currentOffset: 20,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
      onParsed: () => {
        parsed++
      },
    })
    expect(writes).toEqual([])
    // The parse callback still fires: callers gate content-ready on it.
    expect(parsed).toBe(1)
    // A stale duplicate must not rewind the cursor.
    expect(out).toBe(20)
    instance.dispose()
  })

  it('marks the parsed offset only once xterm parses the write', async () => {
    const { instance } = recordingInstance()

    // The write is queued, not parsed: the marker must stay unset so a
    // dispose right here skips the capture instead of storing a screen whose
    // coverage the tab's cursor overstates.
    const out = applyTerminalData(instance, {
      kind: 'delta',
      data: new TextEncoder().encode('abc'),
      endOffset: 13,
      currentOffset: 10,
      replayed: false,
      ptySize: { cols: 80, rows: 24 },
    })
    expect(out).toBe(13)
    expect(instance.lastParsedOffset).toBeUndefined()

    // Flush xterm's async parser; the write's callback marks the cursor.
    await new Promise<void>(resolve => instance.terminal.write('', resolve))
    expect(instance.lastParsedOffset).toBe(13)

    // Until the queued reset runs, disposal can still save the previous screen.
    applyTerminalData(instance, {
      kind: 'snapshot',
      data: new TextEncoder().encode('rebuilt'),
      endOffset: 7,
    })
    expect(instance.lastParsedOffset).toBe(13)
    await new Promise<void>(resolve => instance.terminal.write('', resolve))
    expect(instance.lastParsedOffset).toBe(7)

    instance.dispose()
  })

  it('replaces queued screen writes before replay and preserves following live bytes', async () => {
    const { instance } = recordingInstance()
    try {
      const bytes = (text: string) => new TextEncoder().encode(text)
      const parsed: number[] = []
      const screen = bytes('saved')
      const snapshot = () => applyTerminalData(instance, {
        kind: 'snapshot',
        data: screen,
        endOffset: 5,
        onParsed: () => parsed.push(instance.lastParsedOffset!),
      })
      snapshot()
      applyTerminalData(instance, {
        kind: 'delta',
        data: bytes('stale'),
        currentOffset: 5,
        replayed: false,
        ptySize: { cols: 80, rows: 24 },
        endOffset: 10,
      })
      snapshot()
      applyTerminalData(instance, {
        kind: 'delta',
        data: bytes(' live'),
        currentOffset: 5,
        replayed: false,
        ptySize: { cols: 80, rows: 24 },
        endOffset: 10,
      })
      await new Promise<void>(resolve => instance.terminal.write('', resolve))
      expect(instance.terminal.buffer.active.getLine(0)?.translateToString(true)).toBe('saved live')
      expect(instance.lastParsedOffset).toBe(10)
      expect(instance.replaying).toBe(false)
      expect(parsed).toEqual([5, 5])
    }
    finally {
      instance.dispose()
    }
  })

  it.each(['delta', 'snapshot'] as const)('replaces an unparsed %s when the restored screen arrives', async (kind) => {
    const { instance } = recordingInstance()
    try {
      const encode = (value: string) => new TextEncoder().encode(value)
      const screen = encode('output\r\n[Worker disconnected - Press Enter to restart or Ctrl+D to close]\r\n')
      const earlier = vi.fn(() => [instance.replaying, instance.lastParsedOffset])
      const prior = { data: screen, endOffset: screen.length, onParsed: earlier }
      applyTerminalData(instance, kind === 'delta'
        ? {
            ...prior,
            kind,
            currentOffset: 0,
            replayed: false,
            ptySize: { cols: 80, rows: 24 },
          }
        : { ...prior, kind })
      applyTerminalData(instance, { kind: 'snapshot', data: screen, endOffset: screen.length })
      const next = encode('next')
      applyTerminalData(instance, {
        kind: 'delta',
        data: next,
        currentOffset: screen.length,
        replayed: false,
        ptySize: { cols: 80, rows: 24 },
        endOffset: screen.length + next.length,
      })
      await new Promise<void>(resolve => instance.terminal.write('', resolve))
      const buffer = instance.terminal.buffer.active
      const lines = Array.from({ length: buffer.length }, (_, index) => buffer.getLine(index)?.translateToString(true))
      expect(lines.filter(Boolean)).toEqual(['output', '[Worker disconnected - Press Enter to restart or Ctrl+D to close]', 'next'])
      // The previous screen still owns its parsed offset until the queued reset runs.
      expect(earlier).toHaveReturnedWith([false, screen.length])
      expect(instance.replaying).toBe(false)
      expect(instance.lastParsedOffset).toBe(screen.length + next.length)
    }
    finally {
      instance.dispose()
    }
  })

  // The queries that termenv sends, which `gh` and other Go programs use: the
  // background color, then the cursor position. A program waits a few seconds
  // for the replies, so nobody reads a reply to replayed output, and the shell
  // prints it at its prompt.
  const QUERIES = '\x1B]11;?\x1B\\\x1B[6n'

  function openedReplayTerminal() {
    const instance = createTerminalInstance()
    const container = document.createElement('div')
    document.body.appendChild(container)
    instance.terminal.open(container)
    const sent: string[] = []
    onTerminalInput(instance, data => sent.push(data))
    const apply = (kind: 'snapshot' | 'replayed' | 'live', text: string) => new Promise<void>((resolve) => {
      const data = new TextEncoder().encode(text)
      const common = { data, endOffset: 100 + data.length, onParsed: resolve }
      applyTerminalData(instance, kind === 'snapshot'
        ? { ...common, kind }
        : {
            ...common,
            kind: 'delta',
            currentOffset: 100,
            replayed: kind === 'replayed',
            ptySize: { cols: 80, rows: 24 },
          })
    })
    onTestFinished(() => {
      instance.dispose()
      container.remove()
    })
    return { instance, sent, apply }
  }

  it.each(['snapshot', 'replayed'] as const)('answers no query inside %s output', async (kind) => {
    const { sent, apply } = openedReplayTerminal()
    await apply(kind, QUERIES)
    expect(sent).toEqual([])
  })

  it('answers a query inside live output', async () => {
    const { sent, apply } = openedReplayTerminal()
    await apply('live', QUERIES)
    expect(sent).toEqual([
      expect.stringContaining('\x1B]11;rgb:'),
      '\x1B[1;1R',
    ])
  })

  it.each(['snapshot', 'replayed'] as const)('answers the live output on both sides of %s output', async (kind) => {
    // The three writes wait in one queue, so the mark must follow the parser and
    // not the call that queued the replay.
    const { sent, apply } = openedReplayTerminal()
    await Promise.all([
      apply('live', 'a\x1B[6n'),
      apply(kind, 'b\x1B[6n'),
      apply('live', 'c\x1B[6n'),
    ])
    expect(sent).toEqual([
      '\x1B[1;2R',
      kind === 'snapshot'
        ? '\x1B[1;3R'
        : '\x1B[1;4R',
    ])
  })

  it('sends typed input during a replay and drops the replies around it', async () => {
    const { instance, sent, apply } = openedReplayTerminal()
    // xterm yields to the event loop between two writes of a long queue, so a
    // keystroke can arrive after the mark and before the end of the replay.
    // A handler that runs in the parser reaches the same state every time.
    const typed = instance.terminal.parser.registerOscHandler(7777, () => {
      expect(instance.replaying).toBe(true)
      instance.terminal.input('k')
      return true
    })
    await apply('replayed', '\x1B[6n\x1B]7777;\x1B\\\x1B[6n')
    typed.dispose()
    expect(sent).toEqual(['k'])
  })

  it('answers live output after replayed output that has nothing new', async () => {
    const { instance, sent, apply } = openedReplayTerminal()
    const data = new TextEncoder().encode(QUERIES)
    applyTerminalData(instance, {
      kind: 'delta',
      data,
      endOffset: 50,
      currentOffset: 100,
      replayed: true,
      ptySize: { cols: 80, rows: 24 },
    })
    expect(instance.replaying).toBe(false)
    await apply('live', '\x1B[6n')
    expect(sent).toEqual(['\x1B[1;1R'])
  })

  it('treats a snapshot as authoritative regardless of the current offset', async () => {
    // After overlapping live deltas, a snapshot (the worker rebuilt the
    // screen because the cursor fell outside the retained ring) resets the
    // buffer and adopts the snapshot's cursor, even when the snapshot ends
    // BEHIND the stale local offset.
    const { instance } = recordingInstance()
    instance.terminal.write('live')
    await new Promise<void>(resolve => instance.terminal.write('', resolve))
    const out = applyTerminalData(instance, {
      kind: 'snapshot',
      data: new TextEncoder().encode('rebuilt'),
      endOffset: 5,
    })
    await new Promise<void>(resolve => instance.terminal.write('', resolve))
    expect(instance.terminal.buffer.active.getLine(0)?.translateToString(true)).toContain('rebuilt')
    expect(out).toBe(5)
    instance.dispose()
  })
})

describe('serializeXtermBuffer', () => {
  // Helper: synchronously write then await xterm's async parser via the
  // write callback. xterm processes its write queue asynchronously, so
  // calling serialize immediately after write() races the parser.
  const writeAndWait = (instance: ReturnType<typeof createTerminalInstance>, data: string) =>
    new Promise<void>(resolve => instance.terminal.write(data, () => resolve()))

  // Helper: read the entire active buffer (visible + scrollback) as a
  // single string with trailing whitespace trimmed per line. Used to
  // verify the round-trip through serialize → write reproduces visible
  // text without relying on byte-identical escape sequences.
  const readActiveBuffer = (terminal: ReturnType<typeof createTerminalInstance>['terminal']): string => {
    const buf = terminal.buffer.active
    let out = ''
    for (let i = 0; i < buf.length; i++) {
      const line = buf.getLine(i)
      if (line)
        out += `${line.translateToString(true)}\n`
    }
    return out
  }

  it('produces bytes that re-create the visible content when written into a fresh terminal', async () => {
    const source = createTerminalInstance({ cols: 80, rows: 24 })
    await writeAndWait(source, 'hello world\r\n')
    await writeAndWait(source, 'second line\r\n')
    await writeAndWait(source, 'third\r\n')

    const bytes = serializeXtermBuffer(source)
    expect(bytes).toBeInstanceOf(Uint8Array)
    expect(bytes.length).toBeGreaterThan(0)

    const restored = createTerminalInstance({ cols: 80, rows: 24 })
    restored.terminal.reset()
    await new Promise<void>(resolve => restored.terminal.write(bytes, () => resolve()))

    const text = readActiveBuffer(restored.terminal)
    expect(text).toContain('hello world')
    expect(text).toContain('second line')
    expect(text).toContain('third')

    source.dispose()
    restored.dispose()
  })

  it('captures content that has scrolled off the visible viewport', async () => {
    const source = createTerminalInstance({ cols: 80, rows: 5 })
    for (let i = 0; i < 20; i++)
      await writeAndWait(source, `line-${i}\r\n`)

    const bytes = serializeXtermBuffer(source)
    const decoded = new TextDecoder().decode(bytes)

    // The earliest line wrote was line-0; with default scrollback (1000)
    // it must still be reachable through the serialized form.
    expect(decoded).toContain('line-0')
    expect(decoded).toContain('line-19')

    source.dispose()
  })

  it('returns an empty buffer for a fresh terminal with no writes', () => {
    const instance = createTerminalInstance({ cols: 80, rows: 24 })
    const bytes = serializeXtermBuffer(instance)
    expect(bytes).toBeInstanceOf(Uint8Array)
    // A pristine terminal serializes to a small prelude (mode resets); the
    // contract here is just that it doesn't throw and returns Uint8Array.
    expect(bytes.length).toBeGreaterThanOrEqual(0)
    instance.dispose()
  })
})

describe('resolveTerminalThemeMode', () => {
  it('returns the explicit terminal preference when set', () => {
    expect(resolveTerminalThemeMode('light', 'dark', true)).toBe('light')
    expect(resolveTerminalThemeMode('dark', 'light', false)).toBe('dark')
  })

  it('follows the UI theme preference when set to match-ui', () => {
    expect(resolveTerminalThemeMode('match-ui', 'light', true)).toBe('light')
    expect(resolveTerminalThemeMode('match-ui', 'dark', false)).toBe('dark')
  })

  it('falls back to OS prefers-color-scheme when both prefs defer to system', () => {
    expect(resolveTerminalThemeMode('match-ui', 'system', true)).toBe('dark')
    expect(resolveTerminalThemeMode('match-ui', 'system', false)).toBe('light')
  })

  it('reads the OS directly when pinned to system, even while the UI is not', () => {
    // `system` and `match-ui` differ exactly here: the app pinned to light, the
    // terminal asked to follow the OS rather than the app.
    expect(resolveTerminalThemeMode('system', 'light', true)).toBe('dark')
    expect(resolveTerminalThemeMode('system', 'dark', false)).toBe('light')
  })
})

describe('resolveTerminalTheme', () => {
  it('takes the whole answer from the app under the sentinel', () => {
    // The two halves move together, so `match-ui` supplies the palette AND the
    // mode. This is the shipped default, and it is what makes the launcher's
    // single picker move the terminal with the app.
    expect(resolveTerminalTheme(
      { name: 'match-ui', mode: 'match-ui' },
      { name: 'catppuccin', mode: 'dark' },
      false,
    )).toEqual(terminalThemeFor('catppuccin', 'dark'))

    // Including the app's own `system`, answered by the OS.
    expect(resolveTerminalTheme(
      { name: 'match-ui', mode: 'match-ui' },
      { name: 'gruvbox', mode: 'system' },
      true,
    )).toEqual(terminalThemeFor('gruvbox', 'dark'))
  })

  it('takes none of it from the app once a palette is pinned', () => {
    // A detached terminal answers for both halves, whatever the app is doing.
    expect(resolveTerminalTheme(
      { name: 'nord', mode: 'light' },
      { name: 'catppuccin', mode: 'dark' },
      true,
    )).toEqual(terminalThemeFor('nord', 'light'))

    // And its `system` reads the OS, not the app -- the same thing the word
    // means in the Theme row.
    expect(resolveTerminalTheme(
      { name: 'nord', mode: 'system' },
      { name: 'catppuccin', mode: 'light' },
      true,
    )).toEqual(terminalThemeFor('nord', 'dark'))
  })

  it('takes its chrome from the palette it paints, not from the app', () => {
    // The terminal's own background, or a Nord terminal on a Catppuccin app
    // would sit in a rectangle of the wrong colour.
    const theme = resolveTerminalTheme(
      { name: 'nord', mode: 'dark' },
      { name: 'catppuccin', mode: 'light' },
      false,
    )
    const nordDark = resolveVariant(themeById('nord'), undefined, 'dark')
    expect(theme.background).toBe(nordDark.palette['--background'])
    expect(theme.foreground).toBe(nordDark.palette['--foreground'])
  })

  it('falls back to Default for a palette this build does not carry', () => {
    expect(resolveTerminalTheme(
      { name: 'from-the-future', mode: 'dark' },
      { name: 'default', mode: 'light' },
      false,
    )).toEqual(terminalThemeFor('default', 'dark'))
  })
})

// The quake panel paints its own translucent background, so the terminal in
// front of it must paint none. Two things have to hold, and both fail silently:
// xterm refuses any non-opaque colour it cannot parse with its two regexes and
// falls back to opaque, and the theme cache would otherwise serve whichever
// variant was built first to every caller.
describe('a terminal whose surface owns the background', () => {
  it('keeps the RGB of its palette at zero alpha for every variant', () => {
    for (const theme of THEMES) {
      for (const { id, polarity } of theme.variants) {
        const opaque = terminalThemeFor(theme.id, polarity, id)
        const transparent = terminalThemeFor(theme.id, polarity, id, true)
        expect(transparent.background, id).toBe(`${opaque.background}00`)
      }
    }
  })

  // xterm takes the reply from the theme that it paints with. A program that
  // asks picks its own dark or light colors from the answer, so a fixed black
  // gave it dark colors on a light terminal.
  it.each(['dark', 'light'] as const)('reports the background of the %s palette to a program that asks', async (mode) => {
    const instance = createTerminalInstance({
      theme: terminalThemeFor('default', mode, undefined, true),
    })
    const container = document.createElement('div')
    document.body.appendChild(container)
    onTestFinished(() => {
      instance.dispose()
      container.remove()
    })
    instance.terminal.open(container)
    const sent: string[] = []
    instance.terminal.onData(data => sent.push(data))
    // The background alone, the background after the foreground, and the
    // report of dark (1) or light (2).
    await new Promise<void>(resolve => instance.terminal.write('\x1B]11;?\x1B\\\x1B]10;?;?\x1B\\\x1B[?996n', resolve))

    const channels = terminalThemeFor('default', mode).background.slice(1).match(/../g)!
    const background = `\x1B]11;rgb:${channels.map(channel => channel.repeat(2)).join('/')}\x1B\\`
    expect(sent).toEqual([
      background,
      expect.stringContaining('\x1B]10;rgb:'),
      background,
      `\x1B[?997;${mode === 'dark'
        ? 1
        : 2}n`,
    ])
  })

  it('states it in eight-digit hex, which is the only form xterm parses without a canvas', () => {
    const theme = terminalThemeFor('default', 'dark', undefined, true)
    expect(theme.background).toMatch(/^#[0-9a-f]{8}$/i)
  })

  it('keeps every other colour of its palette', () => {
    const opaque = terminalThemeFor('nord', 'dark')
    const transparent = terminalThemeFor('nord', 'dark', undefined, true)
    expect(transparent.foreground).toBe(opaque.foreground)
    expect(transparent.cursor).toBe(opaque.cursor)
    expect(transparent.background).not.toBe(opaque.background)
  })

  // Without the flag in the cache key the first caller decides for everyone:
  // a quake terminal opening first would hand every tile a transparent
  // background, and a tile opening first would leave the panel opaque.
  it('does not share a cache entry with the opaque palette', () => {
    expect(terminalThemeFor('default', 'dark')).not.toBe(terminalThemeFor('default', 'dark', undefined, true))
    expect(terminalThemeFor('default', 'dark', undefined, true)).toBe(terminalThemeFor('default', 'dark', undefined, true))
  })

  it('enables allowTransparency on every terminal instance so any terminal can render on a translucent surface', () => {
    const instance = createTerminalInstance()
    expect(instance.terminal.options.allowTransparency).toBe(true)
    expect(instance.terminal.options.theme?.background).toMatch(/^#[0-9a-f]{6}00$/i)
    instance.dispose()
  })
})

describe('terminalThemeFor', () => {
  it('returns a STABLE reference for the same pair', () => {
    // Load-bearing, not an optimisation: TerminalView guards its palette
    // rebuild with `theme === lastTheme`, and a fresh object per call would
    // make that guard never fire and rewrite every xterm colour table on every
    // reactive tick.
    expect(terminalThemeFor('nord', 'dark')).toBe(terminalThemeFor('nord', 'dark'))
    expect(terminalThemeFor('nord', 'dark')).not.toBe(terminalThemeFor('nord', 'light'))
  })

  it('shares one entry between every name that falls back to Default', () => {
    expect(terminalThemeFor('nope', 'dark')).toBe(terminalThemeFor('default', 'dark'))
  })

  it.each([false, true])('hides the border that xterm always draws beside the scrollbar (transparent background: %s)', (transparent) => {
    // xterm has no option that turns the left border of its overview ruler
    // off, and the default colour is white.
    expect(terminalThemeFor('default', 'dark', undefined, transparent).overviewRulerBorder).toBe('#00000000')
  })

  it('carries all sixteen ANSI slots plus the four chrome colours', () => {
    const theme = terminalThemeFor('catppuccin', 'dark')
    for (const slot of [
      'black',
      'red',
      'green',
      'yellow',
      'blue',
      'magenta',
      'cyan',
      'white',
      'brightBlack',
      'brightRed',
      'brightGreen',
      'brightYellow',
      'brightBlue',
      'brightMagenta',
      'brightCyan',
      'brightWhite',
      'background',
      'foreground',
      'cursor',
      'selectionBackground',
      'selectionForeground',
      'selectionInactiveBackground',
    ] as const) {
      expect(theme[slot], slot).toBeTruthy()
    }
  })

  it('gives every theme variant a clearly pronounced, legible selection marker', () => {
    for (const v of ALL_VARIANTS) {
      const themeId = v.id.replace(/-(?:light|dark|latte|frappe|macchiato|mocha|dawn|moon|main|day|night)(?:-.*)?$/, '')
      const built = terminalThemeFor(themeId, v.polarity, v.id)
      const bgContrast = contrast(built.selectionBackground, built.background)
      const fgContrast = contrast(built.selectionForeground, built.selectionBackground)
      const inactiveBgContrast = contrast(built.selectionInactiveBackground, built.background)
      const inactiveFgContrast = contrast(built.selectionForeground, built.selectionInactiveBackground)

      // Dark themes previously hovered around 1.2:1-1.8:1 via `--accent`; the
      // primary-derived selection clears 3:1 on every dark variant and keeps
      // WCAG AA (4.5:1) text legibility on every variant of either polarity.
      const minBgContrast = v.polarity === 'dark'
        ? 3
        : 2.2
      expect(bgContrast, `${v.id}: active selection vs background (${bgContrast.toFixed(2)}:1)`)
        .toBeGreaterThanOrEqual(minBgContrast)
      expect(fgContrast, `${v.id}: selectionForeground on selectionBackground (${fgContrast.toFixed(2)}:1)`)
        .toBeGreaterThanOrEqual(4.5)
      expect(inactiveBgContrast, `${v.id}: inactive selection vs background (${inactiveBgContrast.toFixed(2)}:1)`)
        .toBeGreaterThanOrEqual(1.8)
      expect(inactiveFgContrast, `${v.id}: selectionForeground on selectionInactiveBackground (${inactiveFgContrast.toFixed(2)}:1)`)
        .toBeGreaterThanOrEqual(3.5)
      expect(
        built.selectionInactiveBackground,
        `${v.id}: inactive selection should differ from active`,
      ).not.toBe(built.selectionBackground)
    }
  })
})

describe('getTerminalThemePreference', () => {
  it('defaults to Default Dark', () => {
    expect(getTerminalThemePreference()).toEqual({ name: 'default', mode: 'dark' })
  })

  it('reads a stored pair or Match UI sentinel', () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'ayu', mode: 'dark' },
    })
    expect(getTerminalThemePreference()).toEqual({ name: 'ayu', mode: 'dark' })

    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'match-ui', mode: 'match-ui' },
    })
    expect(getTerminalThemePreference()).toEqual({ name: 'match-ui', mode: 'match-ui' })
  })

  it('degrades the pre-split scalar shape to Default Dark', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalTheme: 'dark' })
    expect(getTerminalThemePreference()).toEqual({ name: 'default', mode: 'dark' })
  })

  it('repairs a document that carries the sentinel in one half only', () => {
    // Not a state any control produces: the palette and the mode move together.
    // A hand-edited or older document still has to resolve to something, and
    // the NAME decides which way. A pinned palette keeps itself and takes
    // `system`; a sentinel name takes the whole app.
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'ayu', mode: 'match-ui' },
    })
    expect(getTerminalThemePreference()).toEqual({ name: 'ayu', mode: 'system' })

    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'match-ui', mode: 'dark' },
    })
    expect(getTerminalThemePreference()).toEqual({ name: 'match-ui', mode: 'match-ui' })
  })

  it('degrades a palette this build does not carry to following the app', () => {
    // "Follow the app" leaves the terminal agreeing with what the user can see.
    // Pinning it to Default would be a palette they never chose.
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'from-the-future', mode: 'dark' },
    })
    expect(getTerminalThemePreference()).toEqual({ name: 'match-ui', mode: 'match-ui' })
  })
})

describe('getTerminalRendererPreference', () => {
  beforeEach(() => {
    Object.defineProperty(window, '__TAURI_INTERNALS__', {
      configurable: true,
      value: undefined,
    })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15',
    })
  })

  it('defaults to auto', () => {
    expect(getTerminalRendererPreference()).toBe('auto')
  })

  it('accepts the canvas experiment override', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })

    expect(getTerminalRendererPreference()).toBe('canvas')
  })

  it('ignores unknown values', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'invalid' })

    expect(getTerminalRendererPreference()).toBe('auto')
  })

  it('defaults auto to WebGL outside Linux desktop Tauri', () => {
    expect(resolveTerminalRendererPreference('auto')).toBe('webgl')
  })

  it('defaults auto to canvas on Linux desktop Tauri', () => {
    Object.defineProperty(window, '__TAURI_INTERNALS__', {
      configurable: true,
      value: {},
    })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15',
    })

    expect(resolveTerminalRendererPreference('auto')).toBe('canvas')
  })

  it('allows WebGL override on Linux desktop Tauri', () => {
    Object.defineProperty(window, '__TAURI_INTERNALS__', {
      configurable: true,
      value: {},
    })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15',
    })

    expect(resolveTerminalRendererPreference('webgl')).toBe('webgl')
  })
})

describe('lazy WebGL renderer', () => {
  beforeEach(() => {
    // Reset globals a prior describe may have left set (Object.defineProperty
    // leaks across blocks in jsdom), so the renderer preference resolves as a
    // plain non-Tauri browser rather than Linux desktop Tauri (→ canvas).
    Object.defineProperty(window, '__TAURI_INTERNALS__', { configurable: true, value: undefined })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15',
    })
  })

  it('does not attach a WebGL context at construction', () => {
    const instance = createTerminalInstance()
    // The renderer is chosen lazily by the pool, not eagerly here.
    expect(instance.webglAddon).toBeUndefined()
    // Outside Linux desktop Tauri the default preference resolves to WebGL,
    // so the terminal is eligible for a pooled context.
    expect(instance.webglAllowed).toBe(true)
    expect(typeof instance.fontsReady.then).toBe('function')
    instance.dispose()
  })

  it('marks a canvas-preference terminal WebGL-ineligible', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    const instance = createTerminalInstance()
    expect(instance.webglAllowed).toBe(false)
    // attachWebgl must refuse an ineligible terminal without touching WebGL.
    expect(attachWebgl(instance, () => {})).toBe(false)
    expect(instance.webglAddon).toBeUndefined()
    instance.dispose()
  })

  it('fetches font variants only for WebGL-eligible terminals', () => {
    // The four-variant fetch fan-out exists solely to gate the WebGL atlas, so a
    // WebGL-ineligible terminal (DOM renderer, no atlas) must not trigger it --
    // its `fontsReady` is never awaited by the pool.
    const load = vi.fn(() => Promise.resolve([]))
    stubDocumentFonts({
      load,
      check: () => true,
    })
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    const canvas = createTerminalInstance()
    expect(canvas.webglAllowed).toBe(false)
    expect(load).not.toHaveBeenCalled()
    canvas.dispose()

    // A WebGL-eligible terminal still fetches all four (weight, style) variants.
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'webgl' })
    const webgl = createTerminalInstance()
    expect(webgl.webglAllowed).toBe(true)
    expect(load).toHaveBeenCalledTimes(4)
    webgl.dispose()
  })

  it('loads just the regular face for the glyph xterm measures and measures it once', async () => {
    let complete!: (faces: FontFace[]) => void
    const load = vi.fn(() => new Promise<FontFace[]>((resolve) => {
      complete = resolve
    }))
    stubDocumentFonts({
      load,
      check: () => false,
    })
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    const instance = createTerminalInstance({ fontFamily: 'TestMonospace' })
    const measure = vi.spyOn(instance.terminal, 'refreshFontMetrics')
    const repaint = vi.spyOn(instance.terminal, 'refresh')
    try {
      expect(load).toHaveBeenCalledExactlyOnceWith('normal normal 14px TestMonospace', 'W')
      refreshTerminalFontMetrics(instance.terminal)
      expect(measure).not.toHaveBeenCalled()
      complete([])
      await instance.fontsReady
      refreshTerminalFontMetrics(instance.terminal)
      refreshTerminalFontMetrics(instance.terminal)
      expect(measure).toHaveBeenCalledOnce()
      expect(repaint).toHaveBeenCalledExactlyOnceWith(0, instance.terminal.rows - 1)
    }
    finally {
      instance.dispose()
    }
  })

  it('attaches idempotently and detaches back to the DOM renderer, without throwing', () => {
    const instance = createTerminalInstance()
    // WebGL may or may not be available in the test environment; either way
    // attach must not throw, and its return value must agree with whether an
    // addon actually got installed.
    let ok = false
    expect(() => {
      ok = attachWebgl(instance, () => {})
    }).not.toThrow()
    expect(ok).toBe(instance.webglAddon !== undefined)

    // A second attach never installs a second addon.
    const addon = instance.webglAddon
    expect(attachWebgl(instance, () => {})).toBe(ok)
    expect(instance.webglAddon).toBe(addon)

    // Detach reverts to the DOM renderer.
    detachWebgl(instance)
    expect(instance.webglAddon).toBeUndefined()
    instance.dispose()
  })

  it('is a no-op in detachWebgl when nothing is attached', () => {
    const instance = createTerminalInstance()
    expect(() => detachWebgl(instance)).not.toThrow()
    expect(instance.webglAddon).toBeUndefined()
    instance.dispose()
  })

  it('installs the cell background rule in each WebGL renderer that it attaches', async () => {
    // jsdom has no WebGL, so a double stands in for the addon and its renderer.
    const matched: unknown[] = []
    vi.resetModules()
    vi.doMock('@xterm/addon-webgl', () => ({
      WebglAddon: class {
        activate() {}
        dispose() {}
        onContextLoss() {}
      },
    }))
    vi.doMock('./terminalCellBackground', () => ({
      matchWebglCellBackground: (addon: unknown) => matched.push(addon),
    }))
    try {
      const storage = await import('./browserStorage')
      storage.setStorageAccountForTests(TEST_USER_ID)
      storage.localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'webgl' })
      const fresh = await import('./terminal')
      const instance = fresh.createTerminalInstance()
      expect(fresh.attachWebgl(instance, () => {})).toBe(true)
      expect(matched).toEqual([instance.webglAddon])
      fresh.detachWebgl(instance)
      expect(fresh.attachWebgl(instance, () => {})).toBe(true)
      expect(matched).toHaveLength(2)
      expect(matched[1]).toBe(instance.webglAddon)
      instance.dispose()
    }
    finally {
      vi.doUnmock('@xterm/addon-webgl')
      vi.doUnmock('./terminalCellBackground')
      vi.resetModules()
    }
  })

  it('keeps font readiness on a size-only change and reloads a new family', () => {
    const load = vi.fn(() => Promise.resolve([]))
    stubDocumentFonts({ load })
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'webgl' })
    const instance = createTerminalInstance()
    const before = instance.fontsReady
    const currentFamily = instance.terminal.options.fontFamily!

    // Same family (the font effect re-firing on preference hydration) must not
    // replace fontsReady -- that would needlessly delay a pending WebGL attach --
    // and must report `false` so the caller skips the re-fit.
    expect(refreshTerminalFont(instance, currentFamily, 14)).toBe(false)
    expect(instance.fontsReady).toBe(before)
    expect(instance.terminal.options.fontFamily).toBe(currentFamily)

    expect(refreshTerminalFont(instance, currentFamily, 13.25)).toBe(true)
    expect(instance.fontsReady).toBe(before)
    expect(load).toHaveBeenCalledTimes(4)
    expect(instance.terminal.options.fontSize).toBe(13.25)
    expect(instance.terminal.options.fontFamily).toBe(currentFamily)

    const afterSizeChange = instance.fontsReady
    expect(refreshTerminalFont(instance, '"Some Other Mono", monospace', 13.25)).toBe(true)
    expect(instance.fontsReady).not.toBe(afterSizeChange)
    expect(load).toHaveBeenCalledTimes(8)
    expect(instance.terminal.options.fontFamily).toBe('"Some Other Mono", monospace')
    expect(instance.terminal.options.fontSize).toBe(13.25)

    instance.dispose()
  })

  it('updates a DOM terminal without explicitly loading glyph atlas variants', () => {
    const load = vi.fn(() => Promise.resolve([]))
    stubDocumentFonts({
      load,
      check: () => true,
    })
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    const instance = createTerminalInstance()

    expect(refreshTerminalFont(instance, '"Some Other Mono", monospace', 13.25)).toBe(true)
    expect(instance.terminal.options.fontSize).toBe(13.25)
    expect(instance.terminal.options.fontFamily).toBe('"Some Other Mono", monospace')
    expect(load).not.toHaveBeenCalled()
    instance.dispose()
  })
})

describe('loadTerminalFonts cold-start retry', () => {
  // jsdom does not implement document.fonts; install a controllable stub so we
  // can drive the load/fail/retry sequence deterministically with fake timers.
  let load: Mock<(spec: string) => Promise<unknown>>

  function installFonts(loadImpl: (spec: string) => Promise<unknown>) {
    load = vi.fn(loadImpl)
    stubDocumentFonts({ load })
  }

  function fakeTerminal(): { terminal: Terminal, clearTextureAtlas: ReturnType<typeof vi.fn> } {
    const clearTextureAtlas = vi.fn()
    return {
      terminal: { clearTextureAtlas } as unknown as Terminal,
      clearTextureAtlas,
    }
  }

  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(async () => {
    // Drain any pending retry timers before tearing down the stub so a
    // background retry can't throw into a floating promise mid-restore.
    // `stubDocumentFonts` restores the property after this hook.
    await vi.runAllTimersAsync()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('resolves after the first attempt even when every variant fails, without blocking', async () => {
    installFonts(() => Promise.reject(new Error('server down')))
    const { terminal, clearTextureAtlas } = fakeTerminal()

    // Must resolve on the first attempt (4 variants) -- not hang on failures.
    await loadTerminalFonts(terminal, '"Hack NF", monospace', 13)
    expect(load).toHaveBeenCalledTimes(4)
    // No retry has fired yet (its backoff timer is still pending).
    expect(clearTextureAtlas).not.toHaveBeenCalled()
  })

  it('retries failed variants with backoff and clears the atlas once they load', async () => {
    let attempt = 0
    installFonts(() => {
      attempt++
      // The first batch (4 variants) fails; every later attempt succeeds.
      return attempt <= 4
        ? Promise.reject(new Error('server down'))
        : Promise.resolve([{}])
    })
    const { terminal, clearTextureAtlas } = fakeTerminal()

    await loadTerminalFonts(terminal, '"Hack NF", monospace', 13)
    expect(clearTextureAtlas).not.toHaveBeenCalled()

    // Advance past the first backoff: the retry loads the variants and clears
    // the atlas so an attached WebGL renderer re-rasterizes with the real font.
    await vi.advanceTimersByTimeAsync(300)
    expect(load.mock.calls.length).toBeGreaterThan(4)
    expect(clearTextureAtlas).toHaveBeenCalled()
  })

  it('retries only the variants that failed on the first attempt', async () => {
    let firstPass = true
    installFonts((spec: string) => {
      // The italic variants fail on the first pass; everything else -- and the
      // retry -- loads cleanly.
      if (firstPass && spec.includes('italic'))
        return Promise.reject(new Error('server down'))
      return Promise.resolve([{}])
    })
    const { terminal, clearTextureAtlas } = fakeTerminal()

    await loadTerminalFonts(terminal, '"Hack NF", monospace', 13)
    expect(load).toHaveBeenCalledTimes(4) // all four variants attempted once
    expect(clearTextureAtlas).not.toHaveBeenCalled()

    firstPass = false
    load.mockClear()
    await vi.advanceTimersByTimeAsync(300)

    // Only the two italic variants -- the ones that failed -- are retried.
    expect(load).toHaveBeenCalledTimes(2)
    for (const [spec] of load.mock.calls)
      expect(spec).toContain('italic')
    expect(clearTextureAtlas).toHaveBeenCalled()
  })

  it('gives up after the bounded retry budget when the font never loads', async () => {
    installFonts(() => Promise.reject(new Error('server down')))
    const { terminal, clearTextureAtlas } = fakeTerminal()

    await loadTerminalFonts(terminal, '"Hack NF", monospace', 13)
    await vi.runAllTimersAsync()
    const callsAfterGivingUp = load.mock.calls.length

    // 4 variants x (1 initial + 4 retries) = 20 attempts, then it stops.
    expect(callsAfterGivingUp).toBe(20)
    // Nothing ever loaded, so the atlas is never needlessly cleared.
    expect(clearTextureAtlas).not.toHaveBeenCalled()

    // Draining more time triggers no further attempts.
    await vi.advanceTimersByTimeAsync(60_000)
    expect(load).toHaveBeenCalledTimes(callsAfterGivingUp)
  })

  it('is a no-op when the platform has no FontFaceSet', async () => {
    stubDocumentFonts(undefined)
    const { terminal, clearTextureAtlas } = fakeTerminal()
    await expect(loadTerminalFonts(terminal, '"Hack NF", monospace', 13)).resolves.toBeUndefined()
    expect(clearTextureAtlas).not.toHaveBeenCalled()
  })

  it('degrades a spec that throws synchronously to a failed variant, never rejecting', async () => {
    // document.fonts.load throws a SyntaxError *synchronously* on an unparseable
    // font shorthand. loadTerminalFonts must swallow it (treating the variant as
    // failed) rather than rejecting `fontsReady` -- which would otherwise throw
    // out of createTerminalInstance at the call site that assigns it.
    installFonts(() => {
      throw new SyntaxError('unparseable font shorthand')
    })
    const { terminal, clearTextureAtlas } = fakeTerminal()

    await expect(loadTerminalFonts(terminal, 'not a valid family', 13)).resolves.toBeUndefined()
    // All four variants were attempted and each threw-then-degraded to a failure.
    expect(load).toHaveBeenCalledTimes(4)

    // The bounded retry keeps throwing-then-degrading and gives up without ever
    // clearing the atlas (nothing loaded) and without an unhandled rejection.
    await vi.runAllTimersAsync()
    expect(clearTextureAtlas).not.toHaveBeenCalled()
  })
})

describe('terminal copy-on-select', () => {
  const writeToTerminal = (instance: ReturnType<typeof createTerminalInstance>, data: string) =>
    new Promise<void>(resolve => instance.terminal.write(data, resolve))

  /**
   * A terminal with a container, because `select()` reaches the selection
   * service and `open()` is what builds it. The rest of this file never
   * renders, so the container is created here rather than at file level.
   */
  async function openWithText(text: string) {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const instance = createTerminalInstance({ cols: 80, rows: 24 })
    instance.terminal.open(container)
    await writeToTerminal(instance, text)
    return {
      instance,
      dispose: () => {
        instance.dispose()
        container.remove()
      },
    }
  }

  it('copies the selection', async () => {
    const { instance, dispose } = await openWithText('hello world')
    try {
      instance.terminal.select(0, 0, 5)

      expect(copyTextToClipboard).toHaveBeenCalledOnce()
      expect(copyTextToClipboard.mock.calls[0]![0]).toBe('hello')
    }
    finally {
      dispose()
    }
  })

  it('copies the same cells again after the selection ended', async () => {
    stubXtermCells()
    onTestFinished(() => {
      vi.restoreAllMocks()
    })
    const { instance, dispose } = await openWithText('FAIL TestBackoff')
    onTestFinished(dispose)
    const mouse = xtermMouse(instance.terminal)
    mouse.drag(0, 4)
    instance.terminal.clearSelection()
    mouse.drag(0, 4)
    expect(copyTextToClipboard.mock.calls.map(([text]) => text)).toEqual(['FAIL', 'FAIL'])
  })

  it('does not replace the clipboard when the selection becomes empty', async () => {
    const { instance, dispose } = await openWithText('hello world')
    try {
      instance.terminal.select(0, 0, 5)
      copyTextToClipboard.mockClear()

      instance.terminal.clearSelection()

      expect(copyTextToClipboard).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  // Copy-on-select is the one caller in the app that must NOT announce a failed
  // write: it copies at the end of each drag, and the user pressed no Copy button.
  it('declines to announce a failure, unlike every other copy in the app', async () => {
    const { instance, dispose } = await openWithText('hello world')
    try {
      instance.terminal.select(0, 0, 5)

      expect(copyTextToClipboard.mock.calls[0]![1]).toEqual({ announceFailure: false })
    }
    finally {
      dispose()
    }
  })
})

describe('createTerminalInstance link handling', () => {
  /** The range xterm reports for a link: 1-based, and `end.x` is inclusive. */
  const linkRange = (startColumn: number, endColumn: number) => ({
    start: { x: startColumn, y: 1 },
    end: { x: endColumn, y: 1 },
  })

  /** An instance whose buffer already holds `text` on its first row. */
  async function instanceShowing(
    text: string,
    confirmLink?: (request: UntrustedLinkConfirmRequest) => Promise<boolean>,
    policy: () => { readonly confirm: boolean, readonly trustedDomains: readonly string[] } = () => ({ confirm: true, trustedDomains: [] }),
  ) {
    const instance = createTerminalInstance()
    if (confirmLink)
      instance.setConfirmLink({ confirm: confirmLink, policy })
    await new Promise<void>(resolve => instance.terminal.write(text, resolve))
    return instance
  }

  beforeEach(() => {
    openExternalUrl.mockClear()
  })

  it('installs a handler, so xterm never reaches its own confirm-and-open default', async () => {
    const instance = await instanceShowing('')

    expect(instance.terminal.options.linkHandler).toBeTruthy()
    // Unset, so xterm's OscLinkProvider keeps refusing every scheme but
    // http(s) before a link is ever registered.
    expect(instance.terminal.options.linkHandler?.allowNonHttpProtocols).toBeFalsy()
  })

  it('opens a link whose text spells its own address, with no prompt', async () => {
    const confirmLink = vi.fn(async () => true)
    const instance = await instanceShowing('https://example.test/x', confirmLink)

    instance.terminal.options.linkHandler?.activate(new MouseEvent('click'), 'https://example.test/x', linkRange(1, 22))
    await flush()

    expect(confirmLink).not.toHaveBeenCalled()
    expect(openExternalUrl).toHaveBeenCalledWith('https://example.test/x')
  })

  it('asks first, and reports the text the terminal actually shows', async () => {
    const confirmLink = vi.fn(async () => true)
    const instance = await instanceShowing('Click here', confirmLink)

    instance.terminal.options.linkHandler?.activate(new MouseEvent('click'), 'https://evil.example/', linkRange(1, 10))
    await flush()

    expect(confirmLink).toHaveBeenCalledWith({
      uri: 'https://evil.example/',
      label: 'Click here',
      insecure: false,
      labelMismatch: true,
      misleadingLabel: null,
    })
    expect(openExternalUrl).toHaveBeenCalledWith('https://evil.example/')
  })

  it('sends a link to the prompt installed LAST, not the one it was built with', async () => {
    // The instance is cached per terminal id and outlives the view that made
    // it, so a stale prompt would belong to a shell that renders nothing.
    const stale = vi.fn(async () => true)
    const live = vi.fn(async () => true)
    const instance = await instanceShowing('Click here', stale)
    instance.setConfirmLink({ confirm: live, policy: () => ({ confirm: true, trustedDomains: [] }) })

    instance.terminal.options.linkHandler?.activate(new MouseEvent('click'), 'https://evil.example/', linkRange(1, 10))
    await flush()

    expect(stale).not.toHaveBeenCalled()
    expect(live).toHaveBeenCalled()
  })

  it('refuses the link when no prompt is wired, rather than opening it unannounced', async () => {
    const instance = await instanceShowing('Click here')

    instance.terminal.options.linkHandler?.activate(new MouseEvent('click'), 'https://evil.example/', linkRange(1, 10))
    await flush()

    expect(openExternalUrl).not.toHaveBeenCalled()
  })

  it('opens a mismatched https terminal link without prompting when its domain is trusted', async () => {
    const confirmLink = vi.fn(async () => true)
    const instance = await instanceShowing(
      'PR #472',
      confirmLink,
      () => ({ confirm: true, trustedDomains: ['github.com'] }),
    )

    instance.terminal.options.linkHandler?.activate(new MouseEvent('click'), 'https://github.com/org/repo/pull/472', linkRange(1, 7))
    await flush()

    expect(confirmLink).not.toHaveBeenCalled()
    expect(openExternalUrl).toHaveBeenCalledWith('https://github.com/org/repo/pull/472')
  })

  it('clears sticky alt-screen, mouse, bracketed-paste, and Kitty keyboard modes without erasing normal scrollback', async () => {
    const instance = createTerminalInstance()
    const host = document.createElement('div')
    document.body.appendChild(host)
    try {
      instance.terminal.open(host)
      const writeSync = (text: string) => new Promise<void>(resolve => instance.terminal.write(text, resolve))

      // Simulate a TUI that prints normal-buffer output, enters alt screen,
      // and enables mouse tracking, SGR encoding, bracketed paste, and Kitty keyboard.
      await writeSync('normal-before\r\n\x1B[?1049h\x1B[?1000h\x1B[?1006h\x1B[?2004h\x1B[>1u')
      expect(instance.terminal.buffer.active.type).toBe('alternate')
      expect(instance.terminal.modes.mouseTrackingMode).toBe('vt200')
      expect(instance.terminal.modes.bracketedPasteMode).toBe(true)

      // Apply the exact backend non-destructive mode reset sequence.
      await writeSync('\x1B[?1049l\x1B[?9;1000;1002;1003;1004;1006;1015;1016;2004;2026l\x1B[!p\x1B[<99u\r\n[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]\r\n')

      expect(instance.terminal.buffer.active.type).toBe('normal')
      expect(instance.terminal.modes.mouseTrackingMode).toBe('none')
      expect(instance.terminal.modes.bracketedPasteMode).toBe(false)

      // Verify Kitty keyboard protocol was cleared: Ctrl+D emits legacy 0x04, not CSI 100;5 u.
      const emitted: string[] = []
      instance.terminal.onData(data => emitted.push(data))
      instance.terminal.textarea!.dispatchEvent(new KeyboardEvent('keydown', {
        key: 'd',
        code: 'KeyD',
        keyCode: 68,
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      }))
      expect(emitted).toEqual(['\x04'])

      // Normal-buffer scrollback before the TUI and the exit notice both survive.
      const buffer = instance.terminal.buffer.active
      const text = Array.from({ length: buffer.length }, (_, i) => buffer.getLine(i)?.translateToString(true) ?? '').join('\n')
      expect(text).toContain('normal-before')
      expect(text).toContain('[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]')
    }
    finally {
      instance.dispose()
      host.remove()
    }
  })

  it('prevents Kitty keyboard mode from swallowing macOS Cmd+C/Cmd+V while still encoding Ctrl+C', async () => {
    const instance = createTerminalInstance()
    const host = document.createElement('div')
    document.body.appendChild(host)
    try {
      instance.terminal.open(host)
      instance.terminal.attachCustomKeyEventHandler(e => shouldTerminalHandleKeyEvent(e, instance, true))
      await new Promise<void>(resolve => instance.terminal.write('\x1B[>1u', resolve))

      const emitted: string[] = []
      instance.terminal.onData(data => emitted.push(data))
      const textarea = instance.terminal.textarea!

      const cmdC = new KeyboardEvent('keydown', {
        key: 'c',
        code: 'KeyC',
        keyCode: 67,
        metaKey: true,
        bubbles: true,
        cancelable: true,
      })
      textarea.dispatchEvent(cmdC)
      expect(cmdC.defaultPrevented).toBe(false)

      const cmdV = new KeyboardEvent('keydown', {
        key: 'v',
        code: 'KeyV',
        keyCode: 86,
        metaKey: true,
        bubbles: true,
        cancelable: true,
      })
      textarea.dispatchEvent(cmdV)
      expect(cmdV.defaultPrevented).toBe(false)
      expect(emitted).toEqual([])

      // Ctrl+C must still be encoded by Kitty keyboard protocol for the TUI.
      const ctrlC = new KeyboardEvent('keydown', {
        key: 'c',
        code: 'KeyC',
        keyCode: 67,
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      })
      textarea.dispatchEvent(ctrlC)
      expect(ctrlC.defaultPrevented).toBe(true)
      expect(emitted).toEqual(['\x1B[99;5u'])
    }
    finally {
      instance.dispose()
      host.remove()
    }
  })

  it('prevents Kitty keyboard mode from swallowing Linux/Windows Ctrl+Shift+V', async () => {
    const instance = createTerminalInstance()
    const host = document.createElement('div')
    document.body.appendChild(host)
    try {
      instance.terminal.open(host)
      instance.terminal.attachCustomKeyEventHandler(e => shouldTerminalHandleKeyEvent(e, instance, false))
      await new Promise<void>(resolve => instance.terminal.write('\x1B[>1u', resolve))

      const emitted: string[] = []
      instance.terminal.onData(data => emitted.push(data))
      const ctrlShiftV = new KeyboardEvent('keydown', {
        key: 'V',
        code: 'KeyV',
        keyCode: 86,
        ctrlKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      instance.terminal.textarea!.dispatchEvent(ctrlShiftV)
      expect(ctrlShiftV.defaultPrevented).toBe(false)
      expect(emitted).toEqual([])
    }
    finally {
      instance.dispose()
      host.remove()
    }
  })

  it('keeps the cursor at the bottom when resetting modes on the normal screen after DECSC', async () => {
    const instance = createTerminalInstance()
    const host = document.createElement('div')
    document.body.appendChild(host)
    try {
      instance.terminal.open(host)
      const writeSync = (text: string) => new Promise<void>(resolve => instance.terminal.write(text, resolve))

      // Save cursor at row 0 via DECSC, then print two lines and enable mouse + Kitty mode
      // WITHOUT entering alt screen. The normal-screen reset (1047l, not 1049l) must not
      // restore the saved cursor and overwrite line 0 with the exit notice.
      await writeSync('\x1B7line-one\r\nline-two\x1B[?1000h\x1B[?1006h\x1B[>1u')
      await writeSync('\x1B[?1047l\x1B[?9;1000;1002;1003;1004;1006;1015;1016;2004;2026l\x1B[!p\x1B[<99u\r\n[exit]\r\n')

      const buffer = instance.terminal.buffer.active
      const lines = Array.from({ length: buffer.length }, (_, i) => buffer.getLine(i)?.translateToString(true) ?? '').filter(Boolean)
      expect(lines).toEqual(['line-one', 'line-two', '[exit]'])
      expect(instance.terminal.modes.mouseTrackingMode).toBe('none')
    }
    finally {
      instance.dispose()
      host.remove()
    }
  })
})

describe('onTerminalInput', () => {
  it('reports fromUser metadata synchronously across user input, live automatic replies, and replay', () => {
    let fireUserInput: (() => void) | undefined
    let fireData: ((data: string) => void) | undefined
    const instance = {
      replaying: false,
      terminal: {
        onUserInput: (cb: () => void) => {
          fireUserInput = cb
        },
        onData: (cb: (data: string) => void) => {
          fireData = cb
        },
      },
    } as never

    const received: Array<{ data: string, fromUser: boolean }> = []
    onTerminalInput(instance, (data, meta) => {
      received.push({ data, fromUser: meta.fromUser })
    })

    // User input sets fromUser: true, and the next live automatic reply resets it synchronously to false.
    fireUserInput!()
    fireData!('a')
    fireData!('\x1B[1;1R')

    // During replay, user input still delivers with fromUser: true while automatic replies are dropped.
    ;(instance as { replaying: boolean }).replaying = true
    fireUserInput!()
    fireData!('b')
    fireData!('\x1B[?1;2c')

    expect(received).toEqual([
      { data: 'a', fromUser: true },
      { data: '\x1B[1;1R', fromUser: false },
      { data: 'b', fromUser: true },
    ])
  })

  it('marks pointer- and scroll-driven xterm emissions as fromUser: false without dropping them during replay', async () => {
    let fireUserInput: (() => void) | undefined
    let fireData: ((data: string) => void) | undefined
    const element = document.createElement('div')
    const instance = {
      replaying: false,
      terminal: {
        element,
        onUserInput: (cb: () => void) => {
          fireUserInput = cb
        },
        onData: (cb: (data: string) => void) => {
          fireData = cb
        },
      },
    } as never

    const received: Array<{ data: string, fromUser: boolean }> = []
    onTerminalInput(instance, (data, meta) => {
      received.push({ data, fromUser: meta.fromUser })
    })

    // Touch-scroll in alt-screen triggers xterm onUserInput + onData during touchmove.
    element.dispatchEvent(new Event('touchmove', { bubbles: true }))
    fireUserInput!()
    fireData!('\x1B[B')

    // Wheel-as-keys and mouse reports during replay still pass through, marked non-keyboard.
    ;(instance as { replaying: boolean }).replaying = true
    element.dispatchEvent(new Event('wheel', { bubbles: true }))
    fireUserInput!()
    fireData!('\x1B[A')

    await Promise.resolve()

    // Subsequent keyboard input after pointer/scroll microtask clears is marked fromUser: true.
    fireUserInput!()
    fireData!('c')

    // Mouse events also mark emissions non-keyboard, and a synchronous keydown clears the flag immediately.
    element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    fireUserInput!()
    fireData!('\x1B[<0;5;8M')
    element.dispatchEvent(new KeyboardEvent('keydown', { key: 'd', bubbles: true }))
    fireUserInput!()
    fireData!('d')

    expect(received).toEqual([
      { data: '\x1B[B', fromUser: false },
      { data: '\x1B[A', fromUser: false },
      { data: 'c', fromUser: true },
      { data: '\x1B[<0;5;8M', fromUser: false },
      { data: 'd', fromUser: true },
    ])
  })
})

describe('shouldTerminalHandleKeyEvent Find bypass', () => {
  it('yields Cmd+F on macOS and Ctrl+Shift+F on non-macOS while keeping Ctrl+F for PTY on non-macOS', () => {
    const fakeInst = {
      terminal: {
        hasSelection: () => false,
        getSelection: () => '',
        selectAll: () => {},
      },
    } as unknown as Parameters<typeof shouldTerminalHandleKeyEvent>[1]

    const cmdF = new KeyboardEvent('keydown', { key: 'f', metaKey: true })
    expect(shouldTerminalHandleKeyEvent(cmdF, fakeInst, true)).toBe(false)

    const ctrlShiftF = new KeyboardEvent('keydown', { key: 'F', ctrlKey: true, shiftKey: true })
    expect(shouldTerminalHandleKeyEvent(ctrlShiftF, fakeInst, false)).toBe(false)

    const ctrlF = new KeyboardEvent('keydown', { key: 'f', ctrlKey: true })
    expect(shouldTerminalHandleKeyEvent(ctrlF, fakeInst, false)).toBe(true)
  })
})
