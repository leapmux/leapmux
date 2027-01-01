import type { Terminal } from '@xterm/xterm'

/**
 * Scrolls a real terminal to the top of its buffer.
 *
 * `scrollToTop` goes through the viewport of xterm, which scrolls only after a layout, and jsdom has none.
 */
export function scrollBufferToTop(terminal: Terminal): void {
  const { _core: core } = terminal as unknown as { _core: { _bufferService: { scrollLines: (lines: number) => void } } }
  core._bufferService.scrollLines(-terminal.buffer.active.viewportY)
}
