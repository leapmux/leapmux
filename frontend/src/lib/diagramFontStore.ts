// Reactive store for the resolved UI and monospace font stacks sent to Pele.
//
// `PreferencesApplier` (`~/app.tsx`) writes the resolved stacks onto
// `document.documentElement` (`--ui-font-family`, `--mono-font-family`) and
// pushes them here so `--font-sans` / `--pele-font` in CSS match Pele's
// `OffscreenCanvas` layout metrics everywhere (inline, expanded dialogs, and
// SVG export), without requiring `renderMermaid.ts` to read `PreferencesProvider`.

import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'
import { registerTestResetHook } from '~/lib/testResetHooks'

export interface DiagramFontStacks {
  readonly sans: string
  readonly mono: string
}

const DEFAULT_FONTS: DiagramFontStacks = {
  sans: DESIGN_TOKENS.typography.sansStack,
  mono: DEFAULT_MONO_FONT_FAMILY,
}

let currentFonts: DiagramFontStacks = DEFAULT_FONTS
const listeners = new Set<() => void>()
const testResetHooks = new Set<() => void>()

/**
 * Append the built-in sans fallback stack to a custom UI font family so
 * missing-glyph fallback matches between CSS `--ui-font-family` and Pele's
 * `OffscreenCanvas` measurer. Returns `undefined` when no custom font is set.
 */
export function resolveUiFontStack(uiFontFamily: string | undefined): string | undefined {
  const trimmedUi = uiFontFamily?.trim()
  return trimmedUi
    ? `${trimmedUi}, ${DESIGN_TOKENS.typography.sansStack}`
    : undefined
}

/** Stable string key identifying one pair of diagram font stacks. */
export function diagramFontsKey(fonts: DiagramFontStacks): string {
  return `${fonts.sans}\0${fonts.mono}`
}

/** True when `fonts` still matches the active diagram font stacks. */
export function diagramFontsStillCurrent(fonts: DiagramFontStacks): boolean {
  return currentFonts.sans === fonts.sans && currentFonts.mono === fonts.mono
}

/** Current resolved UI and monospace font stacks for Mermaid layout metrics. */
export function diagramFonts(): DiagramFontStacks {
  return currentFonts
}

/**
 * Update the resolved diagram font stacks and notify subscribers when either
 * stack changes. Uses `resolveUiFontStack` so Pele's layout metrics match the
 * `--ui-font-family` value that `PreferencesApplier` writes onto `html`.
 */
export function setDiagramFonts(uiFontFamily: string | undefined, monoFontFamily: string): void {
  const sans = resolveUiFontStack(uiFontFamily) ?? DESIGN_TOKENS.typography.sansStack
  const trimmedMono = monoFontFamily.trim()
  const mono = trimmedMono || DEFAULT_MONO_FONT_FAMILY

  if (currentFonts.sans === sans && currentFonts.mono === mono)
    return

  currentFonts = { sans, mono }
  for (const listener of listeners)
    listener()
}

/** Subscribe to diagram font stack changes. Returns an unsubscribe callback. */
export function onDiagramFontChange(invalidate: () => void): () => void {
  listeners.add(invalidate)
  return () => {
    listeners.delete(invalidate)
  }
}

/**
 * Register a test-only teardown hook run by `_resetDiagramFontsForTests`.
 * Returns an unregister callback so tests that register temporary spies can
 * clean them up. Lets `vitest.setup.ts` clear dependent Mermaid render caches
 * between tests without statically importing `renderMermaid.ts` ahead of
 * per-file `vi.mock`.
 */
export function _registerDiagramFontResetHookForTests(reset: () => void): () => void {
  testResetHooks.add(reset)
  return () => {
    testResetHooks.delete(reset)
  }
}

/** Reset the active font stacks and registered render caches between tests without bumping signals. */
export function _resetDiagramFontsForTests(): void {
  currentFonts = DEFAULT_FONTS
  for (const reset of testResetHooks)
    reset()
}

registerTestResetHook(_resetDiagramFontsForTests)
