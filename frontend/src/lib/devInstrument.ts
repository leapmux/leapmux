/**
 * Emit development events for end-to-end timing and instrumentation tests.
 *
 * The detail function defers the timestamp and event data so production
 * browsers pay only a single falsy property check when neither build-time
 * `import.meta.env.LEAPMUX_DEV` nor runtime `window.__LEAPMUX_DEV__` is set.
 * E2E fixtures set `window.__LEAPMUX_DEV__ = true` via `addInitScript`, so
 * `task test-e2e` shares the same built frontend cache as regular builds.
 *
 * tests/e2e/claude-code/agent-startup.spec.ts listens for these events to measure handler latency:
 * - leapmux:rpc-send.
 * - leapmux:rpc-recv.
 */
interface DevInstrumentWindow {
  __LEAPMUX_DEV__?: boolean
}

export function emitDevEvent(name: string, detail: () => Record<string, unknown>): void {
  if (typeof window === 'undefined')
    return
  if (import.meta.env.LEAPMUX_DEV || (window as Window & DevInstrumentWindow).__LEAPMUX_DEV__) {
    window.dispatchEvent(new CustomEvent(name, {
      detail: detail(),
    }))
  }
}
