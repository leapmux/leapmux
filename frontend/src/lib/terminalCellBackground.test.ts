// @vitest-environment jsdom
import type { WebglAddon } from '@xterm/addon-webgl'
import type { ITheme, Terminal } from '@xterm/xterm'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from 'vitest'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { localStorageClearForTests } from './browserStorage'
import { createTerminalInstance, terminalThemeFor } from './terminal'
import { matchDomCellBackground, matchWebglCellBackground } from './terminalCellBackground'

let matchMedia: ReturnType<typeof stubMatchMedia>

beforeEach(() => {
  localStorageClearForTests()
  matchMedia = stubMatchMedia()
})

afterEach(() => {
  matchMedia.restore()
})

const channelsOf = (hex: string) => hex.slice(1).match(/../g)!.map(channel => Number.parseInt(channel, 16))

describe('matchDomCellBackground', () => {
  const opaqueBackground = terminalThemeFor('default', 'dark').background
  const theme = terminalThemeFor('default', 'dark', undefined, true)
  const [red, green, blue] = channelsOf(opaqueBackground) as [number, number, number]
  const ownColor = `48;2;${red};${green};${blue}`
  const seeThrough = `rgba(${red}, ${green}, ${blue}, 0)`
  const solid = `rgb(${red}, ${green}, ${blue})`

  /** Open a terminal in the DOM renderer, and read the computed background of the cells that show `CELL`. */
  function openedTerminal(initialTheme: ITheme) {
    const instance = createTerminalInstance({ theme: initialTheme })
    const container = document.createElement('div')
    document.body.appendChild(container)
    onTestFinished(() => {
      instance.dispose()
      container.remove()
    })
    instance.terminal.open(container)
    matchDomCellBackground(instance.terminal)
    return {
      terminal: instance.terminal,
      write: (data: string) => new Promise<void>(resolve => instance.terminal.write(data, resolve)),
      cellBackground: () => {
        // jsdom lays nothing out, so xterm schedules no frame. Render the row
        // as its frame does.
        ;(instance.terminal as any)._core._renderService._renderer.value.renderRows(0, 0)
        const cell = [
          ...container.querySelectorAll('.xterm-rows span'),
        ].find(span => span.textContent === 'CELL')
        if (!cell)
          throw new Error('The row shows no cell.')
        return getComputedStyle(cell).backgroundColor
      },
    }
  }

  async function backgroundOf(initialTheme: ITheme, sgr: string) {
    const { write, cellBackground } = openedTerminal(initialTheme)
    await write(`\x1B[${sgr}mCELL\x1B[0m`)
    return cellBackground()
  }

  it('leaves a cell in the terminal\'s own 24-bit color as see-through as the background', async () => {
    expect(await backgroundOf(theme, ownColor)).toBe(seeThrough)
  })

  it('leaves a cell in a palette color that equals the background see-through', async () => {
    expect(await backgroundOf({ ...theme, blue: opaqueBackground }, '44')).toBe(seeThrough)
  })

  it.each([
    ['a 24-bit color one step away', `48;2;${red};${green};${blue + 1}`, `rgb(${red}, ${green}, ${blue + 1})`],
    ['a palette color', '48;5;196', 'rgb(255, 0, 0)'],
  ])('keeps %s opaque', async (_name, sgr, want) => {
    expect(await backgroundOf(theme, sgr)).toBe(want)
  })

  it('keeps the cell opaque on an opaque background', async () => {
    expect(await backgroundOf(terminalThemeFor('default', 'dark'), ownColor)).toBe(solid)
  })

  it.each([
    ['24-bit', ownColor],
    ['palette', '44'],
  ])('paints a %s cell in the old background color solid after a theme change', async (_name, sgr) => {
    const { terminal, write, cellBackground } = openedTerminal({ ...theme, blue: opaqueBackground })
    await write(`\x1B[${sgr}mCELL\x1B[0m`)
    expect(cellBackground()).toBe(seeThrough)

    terminal.options.theme = {
      ...terminalThemeFor('default', 'light', undefined, true),
      blue: opaqueBackground,
    }
    expect(cellBackground()).toBe(solid)
  })

  it('compares with the background that a program set', async () => {
    const { write, cellBackground } = openedTerminal(theme)
    await write(`\x1B[${ownColor}mCELL\x1B[0m\x1B]11;#123456\x1B\\`)
    expect(cellBackground()).toBe(solid)
    // OSC 111 restores the background of the theme.
    await write('\x1B]111\x1B\\')
    expect(cellBackground()).toBe(seeThrough)
  })

  it('changes nothing when the renderer has another shape', () => {
    expect(() => matchDomCellBackground({} as Terminal)).not.toThrow()
  })
})

describe('matchWebglCellBackground', () => {
  // jsdom has no WebGL, so this double paints a rectangle as xterm does: the
  // color in four floats, and always an alpha of 1. The E2E spec
  // 077-see-through-terminals covers the real renderer.
  function makeAddon(backgroundRgba: number) {
    class RectangleRenderer {
      _themeService = {
        colors: {
          background: { css: '', rgba: backgroundRgba },
          ansi: [],
        },
      }

      _updateRectangle(vertices: { attributes: Float32Array }, offset: number, rgb: number) {
        vertices.attributes.set([
          0,
          0,
          1,
          1,
          (rgb >> 16) / 255,
          (rgb >> 8 & 0xFF) / 255,
          (rgb & 0xFF) / 255,
          1,
        ], offset)
      }
    }
    const value = new RectangleRenderer()
    const addon = {
      _renderer: {
        _rectangleRenderer: { value },
      },
    } as unknown as WebglAddon
    const alphaOf = (rgb: number) => {
      const vertices = {
        attributes: new Float32Array(16),
      }
      value._updateRectangle(vertices, 8, rgb)
      return vertices.attributes[15]
    }
    return { addon, alphaOf }
  }

  it('gives a run in the terminal\'s own color the alpha of the background, and no other run', () => {
    const { addon, alphaOf } = makeAddon(0x1A191700)
    matchWebglCellBackground(addon)
    matchWebglCellBackground(addon)
    expect(alphaOf(0x1A1917)).toBe(0)
    expect(alphaOf(0x1A1918)).toBe(1)
    expect(alphaOf(0x000000)).toBe(1)
  })

  it('keeps the run opaque on an opaque background, with a red channel above 127', () => {
    const { addon, alphaOf } = makeAddon(0xEFF1F5FF)
    matchWebglCellBackground(addon)
    expect(alphaOf(0xEFF1F5)).toBe(1)
  })

  it('matches a light background, whose packed color has the sign bit set', () => {
    const { addon, alphaOf } = makeAddon(0xEFF1F500)
    matchWebglCellBackground(addon)
    expect(alphaOf(0xEFF1F5)).toBe(0)
  })

  it('changes nothing when the renderer has another shape', () => {
    expect(() => matchWebglCellBackground({} as WebglAddon)).not.toThrow()
  })

  // CI runs no E2E test, so an upgrade that moves the hook must fail here.
  it('finds the names of the hook in the installed WebGL renderer', () => {
    const bundle = readFileSync(createRequire(import.meta.url).resolve('@xterm/addon-webgl').replace(/\.js$/, '.mjs'), 'utf8')
    for (const name of ['_rectangleRenderer.value=new', '_updateRectangle(', 'this._themeService.colors.background.rgba'])
      expect(bundle, name).toContain(name)
  })
})
