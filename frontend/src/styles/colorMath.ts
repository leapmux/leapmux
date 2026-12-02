// Shared colour maths: parse a palette token's colour, blend in OKLab, and
// measure WCAG 2.x contrast.
//
// Used at build time by vanilla-extract stylesheets (`~/styles/diagramPalette`)
// and by the palette verification test suites (`themes.test.ts`,
// `codePalette.test.ts`, `diagramPalette.test.ts`, `ThemeSwatch.test.tsx`).
// Pure TypeScript with zero browser, DOM, or SolidJS imports so Node build
// evaluation runs cleanly.

/** One colour as 8-bit sRGB channels. */
export type Rgb = [number, number, number]

/**
 * Read `#rrggbb`, `rgb(r g b)` or `rgba(r, g, b, a)` into channels.
 *
 * Returns undefined for anything else -- a `var()` indirection, a `color-mix()`
 * expression, `transparent` -- so a caller can report which token it could not
 * read instead of measuring a zero.
 */
export function parseColor(value: string): Rgb | undefined {
  const hex = /^#([0-9a-f]{6})$/i.exec(value.trim())
  if (hex) {
    const n = Number.parseInt(hex[1]!, 16)
    return [(n >> 16) & 0xFF, (n >> 8) & 0xFF, n & 0xFF]
  }
  const fn = /^rgba?\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)/i.exec(value.trim())
  if (fn) {
    return [
      Number(fn[1]),
      Number(fn[2]),
      Number(fn[3]),
    ]
  }
  return undefined
}

/** WCAG 2.x relative luminance. */
export function luminance([r, g, b]: Rgb): number {
  const channel = (v: number) => {
    const s = v / 255
    return s <= 0.03928
      ? s / 12.92
      : ((s + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
}

/**
 * `color-mix(in oklab, a, b <bPercent>%)`, as a six-digit hex string.
 *
 * Follows CSS Color 4 OKLab conversion (linear sRGB -> LMS -> cube-root OKLab
 * interpolation -> inverse back to sRGB) so build-time derived palettes and
 * unit tests match the exact colours the browser paints.
 */
export function mixOklab(a: string, b: string, bPercent: number): string {
  const rgbA = parseColor(a)
  const rgbB = parseColor(b)
  if (!rgbA || !rgbB)
    throw new Error(`cannot mix ${a} and ${b} in oklab`)

  const toLinear = (c: number) => {
    const s = c / 255
    return s <= 0.04045
      ? s / 12.92
      : ((s + 0.055) / 1.055) ** 2.4
  }
  const fromLinear = (v: number) => {
    const clamped = Math.min(1, Math.max(0, v))
    const s = clamped <= 0.0031308
      ? 12.92 * clamped
      : 1.055 * (clamped ** (1 / 2.4)) - 0.055
    return Math.round(s * 255)
  }
  const toOklab = ([r, g, bCh]: Rgb): [number, number, number] => {
    const lr = toLinear(r)
    const lg = toLinear(g)
    const lb = toLinear(bCh)
    const l = Math.cbrt(0.4122214708 * lr + 0.5363325363 * lg + 0.0514459929 * lb)
    const m = Math.cbrt(0.2119034982 * lr + 0.6806995451 * lg + 0.1073969566 * lb)
    const s = Math.cbrt(0.0883024619 * lr + 0.2817188376 * lg + 0.6299787005 * lb)
    return [
      0.2104542553 * l + 0.7936177850 * m - 0.0040720468 * s,
      1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s,
      0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s,
    ]
  }

  const [la, aa, ba] = toOklab(rgbA)
  const [lb, ab, bb] = toOklab(rgbB)
  const t = bPercent / 100
  const L = la * (1 - t) + lb * t
  const A = aa * (1 - t) + ab * t
  const B = ba * (1 - t) + bb * t

  const l_ = L + 0.3963377774 * A + 0.2158037573 * B
  const m_ = L - 0.1055613458 * A - 0.0638541728 * B
  const s_ = L - 0.0894841775 * A - 1.2914855480 * B
  const l = l_ ** 3
  const m = m_ ** 3
  const s = s_ ** 3

  const out: Rgb = [
    fromLinear(+4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s),
    fromLinear(-1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s),
    fromLinear(-0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s),
  ]
  return `#${out.map(c => c.toString(16).padStart(2, '0')).join('')}`
}

/** WCAG 2.x contrast ratio, 1 (identical) to 21 (black on white). */
export function contrast(fg: string, bg: string): number {
  const a = parseColor(fg)
  const b = parseColor(bg)
  if (!a || !b)
    throw new Error(`cannot measure contrast between ${fg} and ${bg}`)
  const [aLuminance, bLuminance] = [
    luminance(a),
    luminance(b),
  ]
  const hi = Math.max(aLuminance, bLuminance)
  const lo = Math.min(aLuminance, bLuminance)
  return (hi + 0.05) / (lo + 0.05)
}
