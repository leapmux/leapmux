// Reactive store for the resolved UI and monospace font stacks sent to Pele.
//
// `PreferencesApplier` (`~/app.tsx`) pushes `preferences.uiFontFamily()` and
// `preferences.monoFontFamily()` here so `renderMermaid.ts` can read live font
// stacks and invalidate cached diagram SVGs on font changes without throwing
// when rendered outside `PreferencesProvider` (e.g. isolated unit tests).

import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'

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

/** Default diagram font stacks used before preferences apply or outside `PreferencesProvider`. */
export function defaultDiagramFonts(): DiagramFontStacks {
  return DEFAULT_FONTS
}

/** Current resolved UI and monospace font stacks for Mermaid layout metrics. */
export function diagramFonts(): DiagramFontStacks {
  return currentFonts
}

/**
 * Update the resolved diagram font stacks and notify subscribers when either
 * stack changes. Combines a custom `uiFontFamily` with the default sans stack
 * so fallback metrics match `--font-sans` in `~/styles/global.css.ts`.
 */
export function setDiagramFonts(uiFontFamily: string | undefined, monoFontFamily: string): void {
  const trimmedUi = uiFontFamily?.trim()
  const sans = trimmedUi
    ? `${trimmedUi}, ${DESIGN_TOKENS.typography.sansStack}`
    : DESIGN_TOKENS.typography.sansStack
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
