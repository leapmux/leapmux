// Shared colour maths: parse a palette token's colour, blend in OKLab, convert
// CSS Color 4 strings to sRGB, and measure WCAG 2.x contrast.
//
// Used by build-time stylesheets and Bun site scripts (`diagramPaletteCore.ts`,
// `prepare-site-diagrams.mjs`, `verify-site-theme.mjs`), browser runtime paths
// (`mermaidSvgExport.ts`, `bootSplashTheme.ts`, `syntaxThemes.ts`, `terminal.ts`),
// and palette verification tests.
// Pure TypeScript with zero browser, DOM, or SolidJS imports so Node, Bun, and
// browser bundles all evaluate it cleanly.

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

/** Format an 8-bit RGB triple as a lowercase `#rrggbb` hex colour string. */
export function rgbToHex([r, g, b]: Rgb): string {
  return `#${[r, g, b].map(c => c.toString(16).padStart(2, '0')).join('')}`
}

/**
 * Normalize a palette colour to a `#rrggbb` hex triple.
 *
 * The theme catalogue states colours as either hex or space-separated CSS
 * Color 4 `rgb(r g b)`. Consumers outside CSS (xterm, web-app manifest, and
 * build-time diagram palette derivation) normalize `rgb(...)` here while
 * returning already-hex or unrecognized strings unchanged.
 */
export function paletteColorToHex(value: string): string {
  const m = /^rgb\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)\s*\)$/.exec(value.trim())
  if (!m)
    return value
  return rgbToHex([
    Number(m[1]),
    Number(m[2]),
    Number(m[3]),
  ])
}

/** Convert one 8-bit sRGB channel (0..255) to linear light (IEC 61966-2-1). */
export function srgbChannelToLinear(channel: number): number {
  const s = channel / 255
  return s <= 0.04045
    ? s / 12.92
    : ((s + 0.055) / 1.055) ** 2.4
}

/** Convert one linear sRGB channel to an 8-bit sRGB byte (IEC 61966-2-1). */
function linearToSrgbByte(v: number): number {
  const clamped = Math.min(1, Math.max(0, v))
  const s = clamped <= 0.0031308
    ? 12.92 * clamped
    : 1.055 * (clamped ** (1 / 2.4)) - 0.055
  return Math.round(s * 255)
}

/** Convert OKLab coordinates `(L, a, b)` to an 8-bit sRGB triple. */
function oklabToRgb(L: number, A: number, B: number): Rgb {
  const l_ = L + 0.3963377774 * A + 0.2158037573 * B
  const m_ = L - 0.1055613458 * A - 0.0638541728 * B
  const s_ = L - 0.0894841775 * A - 1.2914855480 * B
  const l = l_ ** 3
  const m = m_ ** 3
  const s = s_ ** 3

  return [
    linearToSrgbByte(+4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s),
    linearToSrgbByte(-1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s),
    linearToSrgbByte(-0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s),
  ]
}

const CSS_NUMBER_RE = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i
const COLOR_SRGB_FN_RE = /^color\(\s*(srgb|srgb-linear)\s+([^\s/]+)\s+([^\s/]+)\s+([^\s/]+)(?:\s*\/\s*([^\s)]+))?\s*\)$/i
const OKLAB_FN_RE = /^oklab\(\s*([^\s/]+)\s+([^\s/]+)\s+([^\s/]+)(?:\s*\/\s*([^\s)]+))?\s*\)$/i
const OKLCH_FN_RE = /^oklch\(\s*([^\s/]+)\s+([^\s/]+)\s+([^\s/]+)(?:\s*\/\s*([^\s)]+))?\s*\)$/i
const RGB_SPACE_FN_RE = /^rgba?\(\s*([^\s,/]+)\s+([^\s,/]+)\s+([^\s,/]+)(?:\s*\/\s*([^\s)]+))?\s*\)$/i

function parseCssNumber(token: string): number | undefined {
  if (!CSS_NUMBER_RE.test(token))
    return undefined
  const n = Number(token)
  return Number.isFinite(n)
    ? n
    : undefined
}

function parseCssChannel(token: string, percentScale: number): number | undefined {
  if (token.toLowerCase() === 'none')
    return 0
  if (token.endsWith('%')) {
    const n = parseCssNumber(token.slice(0, -1))
    return n === undefined
      ? undefined
      : (n * percentScale) / 100
  }
  return parseCssNumber(token)
}

function parseCssAlpha(token: string | undefined): number | undefined {
  if (token === undefined)
    return undefined
  const raw = parseCssChannel(token, 1)
  if (raw === undefined)
    return Number.NaN
  return Math.min(1, Math.max(0, raw))
}

function parseCssAngleRadians(token: string): number | undefined {
  const lower = token.toLowerCase()
  if (lower === 'none')
    return 0
  if (lower.endsWith('deg')) {
    const n = parseCssNumber(lower.slice(0, -3))
    return n === undefined
      ? undefined
      : (n * Math.PI) / 180
  }
  if (lower.endsWith('grad')) {
    const n = parseCssNumber(lower.slice(0, -4))
    return n === undefined
      ? undefined
      : (n * Math.PI) / 200
  }
  if (lower.endsWith('turn')) {
    const n = parseCssNumber(lower.slice(0, -4))
    return n === undefined
      ? undefined
      : n * 2 * Math.PI
  }
  if (lower.endsWith('rad'))
    return parseCssNumber(lower.slice(0, -3))
  const deg = parseCssNumber(lower)
  return deg === undefined
    ? undefined
    : (deg * Math.PI) / 180
}

/** Format an 8-bit RGB triple with optional alpha as `#rrggbb` or rounded `rgba(r, g, b, a)`. */
export function formatSrgb(rgb: Rgb, alpha: number | undefined): string {
  if (alpha === undefined || alpha >= 1)
    return rgbToHex(rgb)
  const roundedAlpha = Math.round(alpha * 10000) / 10000
  return `rgba(${rgb[0]}, ${rgb[1]}, ${rgb[2]}, ${roundedAlpha})`
}

/**
 * Convert CSS Color 4 (`color(srgb ...)`, `color(srgb-linear ...)`, `oklab(...)`,
 * `oklch(...)`) and space-separated `rgb(r g b [/ a])` strings into standalone
 * SVG 1.1 sRGB `#rrggbb` or comma `rgba(r, g, b, a)` strings.
 *
 * Returns `undefined` when `value` is not one of those formats.
 */
export function cssColor4ToSrgb(value: string): string | undefined {
  const trimmed = value.trim()

  const colorMatch = COLOR_SRGB_FN_RE.exec(trimmed)
  if (colorMatch) {
    const space = colorMatch[1]!.toLowerCase()
    const r = parseCssChannel(colorMatch[2]!, 1)
    const g = parseCssChannel(colorMatch[3]!, 1)
    const b = parseCssChannel(colorMatch[4]!, 1)
    const alpha = parseCssAlpha(colorMatch[5])
    if (r === undefined || g === undefined || b === undefined || Number.isNaN(alpha))
      return undefined
    const toByte = space === 'srgb-linear'
      ? linearToSrgbByte
      : (c: number) => Math.round(Math.min(1, Math.max(0, c)) * 255)
    return formatSrgb([
      toByte(r),
      toByte(g),
      toByte(b),
    ], alpha)
  }

  const oklabMatch = OKLAB_FN_RE.exec(trimmed)
  if (oklabMatch) {
    const L = parseCssChannel(oklabMatch[1]!, 1)
    const a = parseCssChannel(oklabMatch[2]!, 0.4)
    const b = parseCssChannel(oklabMatch[3]!, 0.4)
    const alpha = parseCssAlpha(oklabMatch[4])
    if (L === undefined || a === undefined || b === undefined || Number.isNaN(alpha))
      return undefined
    return formatSrgb(oklabToRgb(L, a, b), alpha)
  }

  const oklchMatch = OKLCH_FN_RE.exec(trimmed)
  if (oklchMatch) {
    const L = parseCssChannel(oklchMatch[1]!, 1)
    const cRaw = parseCssChannel(oklchMatch[2]!, 0.4)
    const hueRad = parseCssAngleRadians(oklchMatch[3]!)
    const alpha = parseCssAlpha(oklchMatch[4])
    if (L === undefined || cRaw === undefined || hueRad === undefined || Number.isNaN(alpha))
      return undefined
    const C = Math.max(0, cRaw)
    return formatSrgb(oklabToRgb(L, C * Math.cos(hueRad), C * Math.sin(hueRad)), alpha)
  }

  const rgbMatch = RGB_SPACE_FN_RE.exec(trimmed)
  if (rgbMatch) {
    const r = parseCssChannel(rgbMatch[1]!, 255)
    const g = parseCssChannel(rgbMatch[2]!, 255)
    const b = parseCssChannel(rgbMatch[3]!, 255)
    const alpha = parseCssAlpha(rgbMatch[4])
    if (r === undefined || g === undefined || b === undefined || Number.isNaN(alpha))
      return undefined
    const clampByte = (c: number) => Math.round(Math.min(255, Math.max(0, c)))
    return formatSrgb([
      clampByte(r),
      clampByte(g),
      clampByte(b),
    ], alpha)
  }

  return undefined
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

  const toOklab = ([r, g, bCh]: Rgb): [number, number, number] => {
    const lr = srgbChannelToLinear(r)
    const lg = srgbChannelToLinear(g)
    const lb = srgbChannelToLinear(bCh)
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

  return rgbToHex(oklabToRgb(L, A, B))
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
