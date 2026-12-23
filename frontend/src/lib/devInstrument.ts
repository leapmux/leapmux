/**
 * Emit development events for end-to-end timing and instrumentation tests.
 *
 * A release build emits nothing. A local build emits when the build-time
 * `import.meta.env.LEAPMUX_DEV` or the runtime `window.__LEAPMUX_DEV__` is set,
 * and the detail function defers the event data until then. E2E fixtures set
 * `window.__LEAPMUX_DEV__ = true` via `addInitScript`, so `task test-e2e` shares
 * the same built frontend cache as regular local builds.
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
  if (import.meta.env.LEAPMUX_TEST_HOOKS && (import.meta.env.LEAPMUX_DEV || (window as Window & DevInstrumentWindow).__LEAPMUX_DEV__)) {
    window.dispatchEvent(new CustomEvent(name, {
      detail: detail(),
    }))
  }
}
