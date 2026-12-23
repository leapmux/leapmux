/**
 * Cells that a program paints in the terminal's own background color.
 *
 * The background of a terminal is translucent, but xterm gives an opaque
 * background to each cell with an explicit color. A full-screen program that
 * repaints the terminal's own color, such as an editor with the same theme,
 * then hides everything that the background lets through. The hooks here give
 * such a cell the alpha of the terminal's background. Every other color stays
 * opaque, so a diff, a status line, and a selection stay legible. kitty has the
 * same rule.
 *
 * xterm has no option for this, and each of its two renderers decides alone, so
 * the hooks wrap one private method in each. They wrap the PROTOTYPE, because
 * xterm builds a new renderer when it gains or loses a WebGL context. When an
 * xterm upgrade moves a method, the cells stay opaque and
 * `terminalCellBackground.test.ts` fails.
 */
import type { WebglAddon } from '@xterm/addon-webgl'
import type { Terminal } from '@xterm/xterm'
import { createLogger } from './logger'

const log = createLogger('terminalCellBackground')

/** A color of xterm: `rgba` holds one byte for each channel, red first. */
interface XtermColor {
  css: string
  rgba: number
}

interface XtermColors {
  background: XtermColor
  ansi: readonly XtermColor[]
}

interface ThemeReader {
  _themeService: { colors: XtermColors }
}

/** The part of xterm's `RectangleRenderer` that paints the background of a run of cells. */
interface RectangleRenderer extends ThemeReader {
  _updateRectangle: (vertices: { attributes: Float32Array }, offset: number, ...rest: unknown[]) => void
}

/** The part of xterm's `DomRendererRowFactory` that sets an inline style on a run of cells. */
interface RowFactory extends ThemeReader {
  _addStyle: (element: HTMLElement, style: string) => void
}

/** The part of xterm's `DomRenderer` that writes the rules of the 256 palette colors. */
interface DomRenderer extends ThemeReader {
  _rowFactory: RowFactory
  _themeStyleElement: HTMLStyleElement
  _terminalSelector: string
  _injectCss: (colors: XtermColors) => void
}

const wrappedPrototypes = new WeakSet<object>()

/**
 * Replace `method` on the prototype of `target` with what `wrap` makes of it,
 * once for each prototype. Return whether this call replaced it.
 */
function wrapMethod<T extends object, K extends keyof T>(
  target: T | undefined,
  method: K,
  wrap: (original: T[K]) => T[K],
): boolean {
  const prototype = target && Object.getPrototypeOf(target) as T
  if (!prototype || typeof prototype[method] !== 'function') {
    log.warn('terminal_cell_background_unavailable', {
      method: String(method),
    })
    return false
  }
  if (wrappedPrototypes.has(prototype))
    return false
  wrappedPrototypes.add(prototype)
  prototype[method] = wrap(prototype[method])
  return true
}

/** The RGB of a color, without its alpha. */
function rgbOf(color: XtermColor): number {
  return color.rgba >>> 8
}

/** Install the rule in the WebGL renderer of `addon`, after a terminal loaded it. */
export function matchWebglCellBackground(addon: WebglAddon): void {
  const renderer = (addon as unknown as {
    _renderer?: { _rectangleRenderer?: { value?: RectangleRenderer } }
  })._renderer?._rectangleRenderer?.value
  wrapMethod(renderer, '_updateRectangle', original => function (this: RectangleRenderer, vertices, offset, ...rest) {
    original.call(this, vertices, offset, ...rest)
    // Read the array after the call, which replaces a full one with a larger
    // one. A rectangle is x, y, width, height, red, green, blue, alpha.
    const { attributes } = vertices
    const { background } = this._themeService.colors
    const painted = Math.round(attributes[offset + 4]! * 255) << 16
      | Math.round(attributes[offset + 5]! * 255) << 8
      | Math.round(attributes[offset + 6]! * 255)
    if (painted === rgbOf(background))
      attributes[offset + 7] = (background.rgba & 0xFF) / 255
  })
}

const INLINE_BACKGROUND = 'background-color:#'

/** Install the rule in the DOM renderer of `terminal`, after `open()`. */
export function matchDomCellBackground(terminal: Terminal): void {
  const renderer = (terminal as unknown as {
    _core?: { _renderService?: { _renderer?: { value?: DomRenderer } } }
  })._core?._renderService?._renderer?.value

  // A 24-bit color is an inline style.
  wrapMethod(renderer?._rowFactory, '_addStyle', original => function (this: RowFactory, element, style) {
    const { background } = this._themeService.colors
    const matches = style.startsWith(INLINE_BACKGROUND)
      && Number.parseInt(style.slice(INLINE_BACKGROUND.length), 16) === rgbOf(background)
    original.call(this, element, matches
      ? `background-color:${background.css}`
      : style)
  })

  // A palette color is a class, whose rule the renderer writes for each theme.
  const wrapped = wrapMethod(renderer, '_injectCss', original => function (this: DomRenderer, colors) {
    original.call(this, colors)
    const rules = colors.ansi.flatMap((color, index) => rgbOf(color) === rgbOf(colors.background)
      ? [`${this._terminalSelector} .xterm-bg-${index} { background-color: ${colors.background.css}; }`]
      : [])
    if (rules.length > 0)
      this._themeStyleElement.textContent += rules.join('')
  })
  // The renderer writes its first rules in its constructor, before the first
  // terminal can bring the hook.
  if (wrapped && renderer)
    renderer._injectCss(renderer._themeService.colors)
}
