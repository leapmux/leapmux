// Framework-free contrast correction shared by build-time palette derivations.

import { contrast, mixOklab, paletteColorToHex } from './colorMath'

/**
 * Mix `base` toward `target` in OKLab in 2% steps until the result meets
 * `minContrast` against every surface. Returns one concrete `#rrggbb` color.
 */
export function ensureContrast(
  base: string,
  target: string,
  surfaces: readonly string[],
  minContrast: number,
): string {
  const baseHex = paletteColorToHex(base)
  const targetHex = paletteColorToHex(target)
  const normalizedSurfaces = surfaces.map(paletteColorToHex)
  const passes = (color: string) =>
    normalizedSurfaces.every(surface => contrast(color, surface) >= minContrast)

  if (passes(baseHex))
    return baseHex

  for (let percent = 2; percent <= 100; percent += 2) {
    const mixed = mixOklab(baseHex, targetHex, percent)
    if (passes(mixed))
      return mixed
  }
  throw new Error(`cannot reach ${minContrast}:1 contrast by mixing ${baseHex} toward ${targetHex}`)
}
