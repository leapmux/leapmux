import type { TerminalInstance } from '~/lib/terminal'
import { webglPool } from '~/lib/webglTerminalPool'

// The E2E suite and the scripts that record the web site read a terminal through
// these hooks, because the WebGL renderer leaves no text in the DOM.
//
// A build contains the hooks only when LEAPMUX_TEST_HOOKS=true asks for them. Vite
// replaces `import.meta.env.LEAPMUX_TEST_HOOKS` with a constant (see vite.config.ts),
// and each export of this module returns at once without it, so a caller needs no
// condition of its own. A script in the page of an installed app therefore cannot
// read what the user typed in a terminal, and cannot type there.

const utf8Encoder = new TextEncoder()
const utf8Decoder = new TextDecoder()

// What the input gate of each terminal forwarded, most recent input last — the
// send-side truth the e2e IME specs assert against, because the terminal
// buffer cannot tell a doubled send from the shell's own echo of the same
// text. A terminal that types all day keeps only its recent input.
const INPUT_LOG_LIMIT = 4096
const inputLogs = new Map<string, string>()

/** Record input that the gate of terminal `id` forwarded. */
export function recordTerminalInput(id: string, data: Uint8Array): void {
  if (!import.meta.env.LEAPMUX_TEST_HOOKS)
    return
  const previous = inputLogs.get(id) ?? ''
  inputLogs.set(id, (previous + utf8Decoder.decode(data)).slice(-INPUT_LOG_LIMIT))
}

/** Forget the input of terminal `id`, whose instance ends. */
export function forgetTerminalInput(id: string): void {
  if (!import.meta.env.LEAPMUX_TEST_HOOKS)
    return
  inputLogs.delete(id)
}

/** The state of TerminalView that the hooks read. */
export interface TerminalTestAccess {
  instance: (id: string) => TerminalInstance | undefined
  activeId: () => string | null
}

function bufferText(instance: TerminalInstance | undefined): string {
  if (!instance)
    return ''
  const buffer = instance.terminal.buffer.active
  let text = ''
  for (let i = 0; i < buffer.length; i++) {
    const line = buffer.getLine(i)
    if (line)
      text += line.translateToString(true)
  }
  return text
}

/** Install the hooks on `window`. */
export function installTerminalTestHooks(terminals: TerminalTestAccess): void {
  if (!import.meta.env.LEAPMUX_TEST_HOOKS)
    return
  if (typeof window === 'undefined')
    return
  const hooks = window as unknown as Record<string, unknown>
  const getActiveInstance = () => {
    const id = terminals.activeId()
    return id === null
      ? undefined
      : terminals.instance(id)
  }

  hooks.__getActiveTerminalText = () => bufferText(getActiveInstance())
  // The same read, keyed by terminal ID.
  //
  // `__getActiveTerminalText` above resolves the active terminal, which EVERY
  // mounted view writes -- so with a tile terminal and the quake panel both up,
  // last writer wins and a test asking about one can be answered about the other.
  // A test that knows which shell it means asks for it.
  hooks.__getTerminalTextById = (id: string) => bufferText(terminals.instance(id))
  hooks.__getActiveTerminalRows = () => getActiveInstance()?.terminal.rows ?? 0
  hooks.__getActiveTerminalBufferType = () => getActiveInstance()?.terminal.buffer.active.type ?? 'normal'
  // The input the active terminal's gate FORWARDED, in order —
  // the send-side counterpart of __getActiveTerminalText. Doubled or lost
  // sends are exact here, whatever the shell redraws onto the screen.
  hooks.__getActiveTerminalInputLog = () =>
    inputLogs.get(terminals.activeId() ?? '') ?? ''
  // Drive input through the same sendInput callback xterm's
  // onData handler uses, so the test exercises the full handleTerminalInput
  // routing (READY → SendInput RPC, EXITED → RestartTerminal RPC) without
  // depending on Playwright's keyboard focusing xterm's hidden textarea.
  hooks.__sendActiveTerminalInput = (text: string) => {
    const instance = getActiveInstance()
    if (!instance?.sendInput)
      return false
    instance.sendInput(utf8Encoder.encode(text))
    return true
  }
  // Where on screen a piece of the active terminal's text sits, as
  // viewport coordinates a real mouse click can use.
  //
  // A spec that clicks an OSC 8 hyperlink has no other way to find it. The
  // WebGL renderer paints to a canvas and leaves `.xterm-rows` empty, so there
  // is no element to target, and the link layer draws no element of its own
  // either. Returning the POINT keeps xterm's own hit testing in the test --
  // the click still goes through the mouse.
  hooks.__activeTerminalPointAt = (text: string) => {
    const instance = getActiveInstance()
    const screen = instance?.terminal.element?.querySelector('.xterm-screen')
    if (!instance || !screen)
      return null
    const terminal = instance.terminal
    const buffer = terminal.buffer.active
    for (let row = 0; row < terminal.rows; row++) {
      const line = buffer.getLine(buffer.viewportY + row)
      const column = line?.translateToString(true).indexOf(text) ?? -1
      if (column < 0)
        continue
      const rect = screen.getBoundingClientRect()
      const rowHeight = rect.height / terminal.rows
      return {
        x: rect.left + ((column + text.length / 2) * rect.width) / terminal.cols,
        y: rect.top + (row + 0.5) * rowHeight,
        // A cell on another row, for a caller that has to make xterm ask for
        // the link again. See `clickTerminalText`.
        awayY: rect.top + (row === 0
          ? 1.5
          : 0.5) * rowHeight,
      }
    }
    return null
  }
  // The WebGL context pool: assert that the number of live
  // contexts stays bounded and that hidden tabs hold none.
  hooks.__webglTerminalCount = () => webglPool.size()
  hooks.__terminalRendererFor = (id: string) => (terminals.instance(id)?.webglAddon
    ? 'webgl'
    : 'dom')
}
