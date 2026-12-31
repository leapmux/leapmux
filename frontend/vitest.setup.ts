import { cleanup } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { afterAll, afterEach, beforeEach, vi } from 'vitest'
import {
  localStorageClearForTests,
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  sessionStorageClearForTests,
  setStorageAccountForTests,
} from './src/lib/browserStorage'
import { setLayoutBridge } from './src/lib/layout'
import { runTestResetHooks } from './src/lib/testResetHooks'
import { settle } from './src/test-support/async'
import {
  installAnsweringWorkers,
  resetWorkerStandIns,
  runWorkerResetHooks,
  settleWorkerRepliesIfDispatched,
} from './src/test-support/fakeWorker'
import { installTestLayoutBridge } from './src/test-support/layoutBridge'
import { installNetworkGuard } from './src/test-support/networkGuard'
import { TEST_USER_ID } from './src/test-support/testAccount'
import '@testing-library/jest-dom/vitest'

declare const jsdom: { window: Window & typeof globalThis } | undefined

let clearPendingRafTimers: (() => void) | null = null

// Stub HTMLCanvasElement.getContext() to suppress jsdom's
// "Not implemented" warning when the canvas npm package is not installed.
//
// `2d` is the one context that answers, because xterm's overview ruler THROWS
// on a null one ("Ctx cannot be null") in its constructor -- and every terminal
// asks for that ruler now, since its width is what `FitAddon` reserves for the
// scrollbar (see `scrollbarWidthPx` in `~/styles/tokens`). A null answer
// there is not a degraded ruler, it is a terminal that cannot be constructed at
// all. The DOM renderer also measures glyph widths through this context. The
// stub gives each code unit a fixed width because jsdom supplies no font data.
//
// Every other context stays null, so the WebGL paths keep taking the branch
// they took before.
function canvas2dStub(): CanvasRenderingContext2D {
  return {
    canvas: null,
    clearRect: () => {},
    fillRect: () => {},
    fillStyle: '',
    font: '',
    measureText: (text: string) => ({ width: text.length * 8 }) as TextMetrics,
  } as unknown as CanvasRenderingContext2D
}

type PopoverProto = HTMLElement & {
  showPopover: () => void
  hidePopover: () => void
  togglePopover: () => boolean
}

function ensurePopoverStyle(): void {
  if (typeof document === 'undefined' || document.head.querySelector('style[data-leapmux-popover-stub]'))
    return
  // jsdom hides closed popovers through its default stylesheet; happy-dom does
  // not ship a UA `[popover]` rule, so hide closed popovers explicitly and
  // show open ones via the stub's data-attribute.
  const popoverStyle = document.createElement('style')
  popoverStyle.dataset.leapmuxPopoverStub = ''
  popoverStyle.textContent = '[popover]:not([data-popover-open]) { display: none !important; } [popover][data-popover-open] { display: block !important; }'
  document.head.append(popoverStyle)
}

const patchedPrototypes = new WeakSet<object>()

function installJsdomPatches(): void {
  if (typeof window === 'undefined' || typeof HTMLElement === 'undefined' || patchedPrototypes.has(HTMLElement.prototype))
    return
  patchedPrototypes.add(HTMLElement.prototype)

  // happy-dom exposes `navigator.clipboard` as a getter-only property on
  // Navigator.prototype, whereas jsdom leaves it absent so tests can assign
  // `Object.assign(navigator, { clipboard: ... })`. Define a writable own
  // property forwarding the initial value so test clipboard stubs work cleanly
  // in both engines.
  if (typeof navigator !== 'undefined') {
    const initialClipboard = navigator.clipboard
    Object.defineProperty(navigator, 'clipboard', {
      value: initialClipboard,
      writable: true,
      configurable: true,
    })
  }

  // jsdom answers window.scrollTo with a "Not implemented" stub that logs an
  // error on every call. The scroll code under test needs the call recorded,
  // not the platform behavior, so a no-op states that contract quietly.
  window.scrollTo = () => {}

  // jsdom has no Worker, and no worker client has a path without one. The
  // stand-in answers each message through the real request handler of the worker
  // module, so a Markdown body, a diff or a token request completes after the
  // stand-in replies, as in the browser. A test awaits it (`findBy*`, `waitFor`,
  // or `settleWorkerReplies`), and a test that needs a client to wait holds the
  // replies of its worker module (`holdWorkerReplies`). A test that stubs its own
  // Worker restores this one with `vi.unstubAllGlobals()`.
  installAnsweringWorkers()

  // Refuse every request to the jsdom document host (`http://localhost:3000`).
  // Any process on this machine can listen there, and a 401 from it signs the
  // test's user out. `installNetworkGuard` states the full rule.
  installNetworkGuard()

  // Node.js 25+ exposes a broken localStorage/sessionStorage stub on globalThis
  // (bare object with no Storage methods). Vitest's jsdom environment uses
  // populateGlobal() which skips keys already present on globalThis, so jsdom's
  // proper Storage never gets applied. Fix this by re-defining the properties
  // as getters that delegate to the jsdom window's Storage implementations.
  if (typeof globalThis.localStorage?.getItem !== 'function' && typeof jsdom !== 'undefined') {
    Object.defineProperty(globalThis, 'localStorage', {
      get: () => jsdom.window.localStorage,
      configurable: true,
    })
  }
  if (typeof globalThis.sessionStorage?.getItem !== 'function' && typeof jsdom !== 'undefined') {
    Object.defineProperty(globalThis, 'sessionStorage', {
      get: () => jsdom.window.sessionStorage,
      configurable: true,
    })
  }

  HTMLCanvasElement.prototype.getContext = ((kind: string) =>
    kind === '2d'
      ? canvas2dStub()
      : null) as typeof HTMLCanvasElement.prototype.getContext

  // jsdom does not implement ResizeObserver; provide an inert stub so
  // components that observe layout changes render without throwing.
  if (typeof globalThis.ResizeObserver === 'undefined') {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }

  // Run requestAnimationFrame synchronously on shallow calls (up to 4 nested
  // frames) in tests so single-frame coalescers and double-rAF layout/focus
  // restoration settle without awaiting a frame. Deeper re-entrant rAF loops
  // (such as `@tanstack/charts/motion`'s tween tick loop) yield via `setTimeout`
  // instead of recursing synchronously on the call stack, preventing
  // `RangeError: Maximum call stack size exceeded` and 200ms spins.
  const MAX_SYNC_RAF_DEPTH = 4
  let rafDepth = 0
  let nextRafId = 1
  const pendingRafTimers = new Map<number, ReturnType<typeof setTimeout>>()
  clearPendingRafTimers = () => {
    for (const timer of pendingRafTimers.values())
      clearTimeout(timer)
    pendingRafTimers.clear()
  }
  globalThis.requestAnimationFrame = ((cb: FrameRequestCallback): number => {
    if (rafDepth >= MAX_SYNC_RAF_DEPTH) {
      const id = nextRafId++
      const timer = setTimeout(() => {
        pendingRafTimers.delete(id)
        rafDepth++
        try {
          cb(performance.now())
        }
        finally {
          rafDepth--
        }
      }, 16)
      pendingRafTimers.set(id, timer)
      return id
    }
    rafDepth++
    try {
      cb(performance.now())
    }
    finally {
      rafDepth--
    }
    return 0
  }) as typeof globalThis.requestAnimationFrame
  globalThis.cancelAnimationFrame = ((id: number) => {
    const timer = pendingRafTimers.get(id)
    if (timer !== undefined) {
      clearTimeout(timer)
      pendingRafTimers.delete(id)
    }
  }) as typeof globalThis.cancelAnimationFrame

  // jsdom does not implement the HTML Popover API. Provide minimal stubs so
  // components that toggle popovers (DropdownMenu, GridSizePopover) don't
  // throw under test. The stubs flip a data-attribute and dispatch a
  // `beforetoggle` event before the state changes, followed by `toggle`.
  if (typeof (HTMLElement.prototype as Partial<PopoverProto>).showPopover !== 'function') {
    ensurePopoverStyle()
    const proto = HTMLElement.prototype as PopoverProto
    const beforeToggle = (element: HTMLElement, oldState: string, newState: string) => {
      const event = new Event('beforetoggle', { cancelable: newState === 'open' })
      Object.defineProperties(event, {
        oldState: { value: oldState },
        newState: { value: newState },
      })
      return element.dispatchEvent(event)
    }
    proto.showPopover = function showPopover(this: HTMLElement) {
      if (this.matches('[data-popover-open]'))
        return
      if (!beforeToggle(this, 'closed', 'open'))
        return
      this.setAttribute('data-popover-open', '')
      this.dispatchEvent(new Event('toggle', { bubbles: true }))
    }
    proto.hidePopover = function hidePopover(this: HTMLElement) {
      if (!this.matches('[data-popover-open]'))
        return
      beforeToggle(this, 'open', 'closed')
      this.removeAttribute('data-popover-open')
      this.dispatchEvent(new Event('toggle', { bubbles: true }))
    }
    proto.togglePopover = function togglePopover(this: HTMLElement) {
      if (this.matches('[data-popover-open]')) {
        this.hidePopover()
        return false
      }
      this.showPopover()
      return this.matches('[data-popover-open]')
    }
  }

  // jsdom doesn't recognize the :popover-open pseudo-class; intercept
  // matches() and document.querySelector() to handle it via the
  // data-attribute the stubs above set.
  const originalMatches = HTMLElement.prototype.matches
  // Cast because lib.dom declares `matches` as a set of overloads whose tag-name
  // forms are TYPE PREDICATES (`selectors: K): this is HTMLElementTagNameMap[K]`),
  // and a plain `(selector: string) => boolean` is not assignable to those. The
  // runtime contract is unchanged -- the delegate below preserves it -- so the
  // assertion is about the declaration's shape, not about behaviour.
  HTMLElement.prototype.matches = function matches(this: HTMLElement, selector: string): boolean {
    if (selector === ':popover-open')
      return this.hasAttribute('data-popover-open')
    return originalMatches.call(this, selector)
  } as typeof HTMLElement.prototype.matches

  const docProto = Object.getPrototypeOf(document) as Document
  const originalQuerySelector = docProto.querySelector
  docProto.querySelector = function querySelector(this: Document, selector: string): Element | null {
    const normalized = selector.includes(':popover-open')
      ? selector.replaceAll(':popover-open', '[data-popover-open]')
      : selector
    return originalQuerySelector.call(this, normalized)
  } as typeof Document.prototype.querySelector

  // jsdom doesn't implement the native <dialog> API; provide stubs so
  // components that wrap <dialog> (Dialog, ConfirmDialog, CloseGridDialog)
  // can mount in tests. Individual tests still override these as needed.
  if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
    HTMLDialogElement.prototype.showModal = function showModal(this: HTMLDialogElement) {
      this.setAttribute('open', '')
    }
    HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement) {
      this.removeAttribute('open')
      this.dispatchEvent(new Event('close'))
    }
  }
}

installJsdomPatches()

// Install a default CRDT bridge before every test so the projection-
// driven layout / tab / floating-window stores have a workspace +
// root tile to render. Tests that need a different userId / workspaceId
// / rootTileId can override by calling installTestBridge() themselves
// inside the test body.
//
// The bridge's reactive signal is created inside a per-test
// `createRoot` so Solid's signal subscription tracking works
// properly. The afterEach disposes the root, releasing the signal +
// any memos that depended on it.
//
// The default bridge seeds a single-LEAF root tile keyed `main-tile`
// so legacy tests that hard-code that id still find a matching node
// in the projection.
let disposeBridgeRoot: (() => void) | null = null

beforeEach(() => {
  installJsdomPatches()
  ensurePopoverStyle()
  createRoot((dispose) => {
    disposeBridgeRoot = dispose
    // No `userId`: `installTestLayoutBridge` defaults to `TEST_USER_ID`, the RAW Hub
    // user id the storage namespace set below is composed around. Stating it
    // here as a literal is how the two identities drift apart.
    installTestLayoutBridge({ workspaceId: 'ws-test', rootTileId: 'main-tile' })
  })
  // Clear browser storage: several stores now seed themselves from sessionStorage
  // on construction (e.g. `createTabMetadataStore` reads `KEY_TAB_MRU` eagerly,
  // before any render can run), and ~20 test files build it transitively through
  // `createTestTabStores`. Without a global clear, state leaked by one test
  // hydrates into the next. Per-file `beforeEach` clears remain where a test
  // needs finer control, but this is the backstop that makes the eager-seed
  // stores safe to construct anywhere.
  sessionStorageClearForTests()
  localStorageClearForTests()
  // Drop the mirror, discard the write queue and forget the cached connection,
  // so nothing the previous test stored is visible to this one.
  resetBrowserStorageForTests()
  // Sign the suite in. Every `leapmux:` key is scoped to an account, and a read
  // or write with none set throws, so without this every test that touches
  // storage -- directly or through a store that seeds itself -- would fail on
  // the namespace rather than on what it means to test. A test that needs a
  // different account, or none, calls `setStorageAccount` /
  // `resetStorageAccountForTests` itself.
  resetStorageAccountForTests()
  // The TEST prime, which installs an empty mirror without opening a database.
  //
  // NO `indexedDB` FACTORY IS STUBBED, here or anywhere global. The synchronous
  // storage tier answers entirely from the mirror, so a test that writes a
  // preference and reads it back needs no database at all -- and installing one
  // for every test would (a) hang under fake timers, because fake-indexeddb's
  // requests never complete when their timer source is frozen, and (b) flip
  // `isIndexedDbAvailable`, which the render-artifact tests assert on. A test
  // that genuinely needs persistence calls `useTestStorage()` from
  // `~/test-support/persistentStorage`, or stubs its own `IDBFactory`.
  //
  // `IDBKeyRange` is a separate question and IS installed globally, by
  // `vitest.idbKeyRange.ts` ahead of this file. It is only the key-range class,
  // whose presence says nothing about whether persistence is available:
  // `isIndexedDbAvailable` reads `indexedDB` alone.
  setStorageAccountForTests(TEST_USER_ID)
  // Reset account-scoped module mirrors and re-subscribe their storage account
  // listeners AFTER `resetStorageAccountForTests()` cleared `accountListeners`
  // and `setStorageAccountForTests(TEST_USER_ID)` primed the test account.
  runTestResetHooks('afterStorageAccount')
})

afterEach(async () => {
  // Explicitly unmount Solid renders and clear stray nodes in every test file
  // so shared-worker (`isolate: false`) files do not leak mounted DOM trees
  // when `@solidjs/testing-library`'s module-level auto-cleanup only registered
  // on the first file loaded in that worker.
  cleanup()
  clearPendingRafTimers?.()
  document.body.innerHTML = ''
  // Run registered test reset hooks only for stores imported in this isolate
  // (e.g. Pierre surface loader before draining worker stand-ins, and syntax
  // theme / diagram font stores after worker resets).
  runTestResetHooks('beforeWorkers')
  runWorkerResetHooks()
  runTestResetHooks('afterWorkers')
  runTestResetHooks('afterStorageAccount')
  // A reply of the stand-in Worker that lands after its test re-runs whatever
  // still reads it: a later test's state, or the render effects of a file whose
  // jsdom is already gone ("document is not defined"). The holds and the
  // records of the test end first. A hold that a test leaves would keep the
  // replies of the next test from their clients, and a client whose reply it
  // keeps waits forever.
  resetWorkerStandIns()
  await settleWorkerRepliesIfDispatched()
  if (disposeBridgeRoot) {
    disposeBridgeRoot()
    disposeBridgeRoot = null
  }
  setLayoutBridge(null)
})

// A navigation of the memory router starts a 0 ms timer that scrolls the window
// (`createMemoryHistory` of @solidjs/router). A test that ends right after a navigation
// leaves that timer pending. Vitest removes the test environment after the last test of a
// file, so the timer of the last test can fire after jsdom is gone. It then fails with
// "window is not defined", and vitest fails the whole run for the unhandled error. A timer
// of an earlier test fires while jsdom exists, against the no-op `window.scrollTo` above, so
// one wait after the last test of each file is enough. Timers of one delay fire in the
// order of their start, so the timer of `settle` fires after the timer of the router.
//
// Under fake timers the router timer never fires, and `settle` would wait until the hook
// times out, so the hook skips the wait then.
afterAll(async () => {
  if (!vi.isFakeTimers())
    await settle()
})
