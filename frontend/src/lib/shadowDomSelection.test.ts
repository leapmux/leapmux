import { afterEach, describe, expect, it, vi } from 'vitest'
import { createComposedSelectionStub, mountPierreShadow } from '~/test-support/shadowDomQueries'
import {
  collectShadowRoots,
  composedContains,
  resolvedSelectionHasText,
  resolveSelectionInContainer,
  selectionClientRectsInContainer,
  selectionRangesInContainer,
  selectionTextInContainer,
  serializePierreNodeText,
} from './shadowDomSelection'
import { selectionInside } from './textSelection'

function mount(html: string): HTMLElement {
  const style = document.createElement('style')
  style.textContent = `
    .block { display: block; }
    .inline { display: inline; }
    .pre { display: block; white-space: pre; }
    .hidden { display: none; }
  `
  document.head.append(style)
  const root = document.createElement('div')
  root.className = 'block'
  root.innerHTML = html
  document.body.append(root)
  return root
}

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
  document.head.innerHTML = ''
  window.getSelection()?.removeAllRanges()
})

describe('open Shadow DOM selection helpers', () => {
  function stubComposedSelection(staticRanges: StaticRange[], overrides: Partial<Selection> = {}): Selection {
    const sel = createComposedSelectionStub(staticRanges, {
      getComposedRanges: vi.fn(() => staticRanges),
      ...overrides,
    })
    vi.spyOn(window, 'getSelection').mockReturnValue(sel)
    return sel
  }

  it('traverses open shadow roots in composedContains and collectShadowRoots', () => {
    const root = mount('<div class="block"></div>')
    const outside = mount('<p class="block">outside</p>')
    const { host, shadow } = mountPierreShadow(root, '<div class="inner"><span id="leaf">text</span></div>')
    const nested = document.createElement('div')
    const nestedShadow = nested.attachShadow({ mode: 'open' })
    nestedShadow.innerHTML = '<em>deep</em>'
    shadow.append(nested)

    expect(composedContains(root, shadow.getElementById('leaf'))).toBe(true)
    expect(composedContains(root, nestedShadow.querySelector('em'))).toBe(true)
    expect(composedContains(root, host)).toBe(true)
    expect(composedContains(root, outside.firstElementChild)).toBe(false)
    expect(composedContains(root, null)).toBe(false)
    expect(collectShadowRoots(root)).toEqual([shadow, nestedShadow])
  })

  it('serializes multi-line Pierre shadow selections without doubling empty lines or leaking chrome', () => {
    const root = mount('')
    const { host, shadow } = mountPierreShadow(
      root,
      '<svg><title>icon</title></svg>'
      + '<style data-theme-css>.tok { color: red; }</style>'
      + '<style data-unsafe-css>.x { display: block; }</style>'
      + '<pre data-diff><code data-code>'
      + '<div data-gutter><div>10</div><div>11</div><div>12</div></div>'
      + '<div data-content>'
      + '<div data-line data-line-num="10"><span>const a = 1</span></div>'
      + '<div data-line data-line-num="11">\n</div>'
      + '<div data-separator="line-info"><div data-separator-content><span>9 unmodified lines</span></div><div data-expand-button>Expand all</div></div>'
      + '<div data-line data-line-num="12"><span>const b = 2</span></div>'
      + '<div data-no-newline>No newline at end of file</div>'
      + '</div></code></pre>',
    )
    const content = shadow.querySelector('[data-content]')!
    const sel = stubComposedSelection([
      {
        startContainer: content,
        startOffset: 0,
        endContainer: content,
        endOffset: content.childNodes.length,
        collapsed: false,
      } as StaticRange,
    ], { anchorNode: host, focusNode: host })

    expect(selectionInside(root)).toBe(sel)
    expect(selectionTextInContainer(sel, root)).toBe('const a = 1\n\nconst b = 2')
  })

  it('clamps cross-root endpoints before and after [data-content] without inversion or chrome leaks', () => {
    const root = mount('<p class="block">Before</p><div id="slot"></div><p class="block">After</p>')
    const { shadow } = mountPierreShadow(
      root.querySelector('#slot')!,
      '<svg id="sprite"><title>sprite</title></svg>'
      + '<pre data-diff><code data-code>'
      + '<div data-gutter><div id="g1">1</div></div>'
      + '<div data-content><div data-line>alpha</div><div data-line>beta</div></div>'
      + '</code></pre>'
      + '<style data-theme-css>.theme { color: blue; }</style>',
    )
    const beforeText = root.querySelectorAll('p')[0]!.firstChild as Text
    const afterText = root.querySelectorAll('p')[1]!.firstChild as Text
    const code = shadow.querySelector('[data-code]')!
    const gutterText = shadow.getElementById('g1')!.firstChild as Text
    const svg = shadow.getElementById('sprite')!
    const themeStyle = shadow.querySelector('style[data-theme-css]')!

    // Light -> shadow ending in [data-gutter] (before [data-content]): skips shadow column cleanly.
    const toGutter = stubComposedSelection([
      {
        startContainer: beforeText,
        startOffset: 0,
        endContainer: gutterText,
        endOffset: 1,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(toGutter, root)).toBe('Before')

    // Light -> shadow ending at (<code data-code>, 2) (after [data-content]): clamps to content end.
    const toAfterCode = stubComposedSelection([
      {
        startContainer: beforeText,
        startOffset: 0,
        endContainer: code,
        endOffset: code.childNodes.length,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(toAfterCode, root)).toBe('Before\nalpha\nbeta')

    // Light -> shadow ending inside <style data-theme-css> after <pre>: clamps to content without leaking CSS.
    const toStyle = stubComposedSelection([
      {
        startContainer: beforeText,
        startOffset: 0,
        endContainer: themeStyle.firstChild!,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(toStyle, root)).toBe('Before\nalpha\nbeta')

    // Shadow -> light starting in <svg> before <pre>: clamps to content start without leaking svg/gutter.
    const fromSvg = stubComposedSelection([
      {
        startContainer: svg,
        startOffset: 0,
        endContainer: afterText,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(fromSvg, root)).toBe('alpha\nbeta\nAfter')

    // Shadow -> light starting in [data-gutter]: clamps to content start.
    const fromGutter = stubComposedSelection([
      {
        startContainer: gutterText,
        startOffset: 0,
        endContainer: afterText,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(fromGutter, root)).toBe('alpha\nbeta\nAfter')

    // Shadow -> light starting at (<code data-code>, 2) after [data-content]: skips shadow column.
    const fromAfterCode = stubComposedSelection([
      {
        startContainer: code,
        startOffset: code.childNodes.length,
        endContainer: afterText,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(fromAfterCode, root)).toBe('After')

    // Shadow -> light starting in <style data-theme-css> after <pre>: skips shadow column.
    const fromStyle = stubComposedSelection([
      {
        startContainer: themeStyle.firstChild!,
        startOffset: 0,
        endContainer: afterText,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(fromStyle, root)).toBe('After')
  })

  it('includes sibling split-diff columns in DOM order on cross-root selections for WYSIWYG parity', () => {
    const root = mount('<p class="block">Before</p><div id="slot"></div><p class="block">After</p>')
    const { shadow } = mountPierreShadow(
      root.querySelector('#slot')!,
      '<pre data-diff data-diff-type="split">'
      + '<code data-code data-deletions><div data-gutter>1</div><div data-content><div data-line>old line 1</div><div data-line>old line 2</div></div></code>'
      + '<code data-code data-additions><div data-gutter>1</div><div data-content><div data-line>new line 1</div><div data-line>new line 2</div></div></code>'
      + '</pre>',
    )
    const beforeText = root.querySelectorAll('p')[0]!.firstChild as Text
    const afterText = root.querySelectorAll('p')[1]!.firstChild as Text
    const delLine1 = shadow.querySelector('[data-deletions] [data-line]')!.firstChild as Text
    const addLine2 = shadow.querySelectorAll('[data-additions] [data-line]')[1]!.firstChild as Text

    // Exiting from [data-deletions] includes the following [data-additions] column in DOM order.
    const fromDeletions = stubComposedSelection([
      {
        startContainer: delLine1,
        startOffset: 4,
        endContainer: afterText,
        endOffset: 5,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(fromDeletions, root)).toBe(
      'line 1\nold line 2\nnew line 1\nnew line 2\nAfter',
    )

    // Entering into [data-additions] includes the preceding [data-deletions] column in DOM order.
    const toAdditions = stubComposedSelection([
      {
        startContainer: beforeText,
        startOffset: 0,
        endContainer: addLine2,
        endOffset: 8,
        collapsed: false,
      } as StaticRange,
    ])
    expect(selectionTextInContainer(toAdditions, root)).toBe(
      'Before\nold line 1\nold line 2\nnew line 1\nnew line',
    )
  })

  it('splices enclosed diffs-container shadow content in document order for light-DOM ranges', () => {
    const root = mount('<p class="block">Intro</p><div id="wrap"></div><p class="block">Outro</p>')
    mountPierreShadow(
      root.querySelector('#wrap')!,
      '<pre data-diff data-diff-type="split">'
      + '<code data-code data-deletions><div data-gutter>1</div><div data-content><div data-line>old</div></div></code>'
      + '<code data-code data-additions><div data-gutter>1</div><div data-content><div data-line>new</div></div></code>'
      + '</pre>',
    )
    const intro = root.querySelectorAll('p')[0]!.firstChild as Text
    const outro = root.querySelectorAll('p')[1]!.firstChild as Text
    const range = document.createRange()
    range.setStart(intro, 0)
    range.setEnd(outro, 5)
    const selection = window.getSelection()!
    selection.removeAllRanges()
    selection.addRange(range)

    const ranges = selectionRangesInContainer(selection, root)
    expect(ranges).toHaveLength(4)
    expect(selectionTextInContainer(selection, root)).toBe('Intro\nold\nnew\nOutro')
  })

  it('returns selection.toString() verbatim for pure light-DOM fallback selections', () => {
    const root = mount('<div class="block"><span style="user-select: none">10</span><span>const x = 1</span></div>')
    const codeSpan = root.querySelectorAll('span')[1]!
    const range = document.createRange()
    range.selectNodeContents(root.firstElementChild!)
    const sel = {
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: root.firstElementChild,
      focusNode: codeSpan.firstChild,
      getRangeAt: () => range,
      // Simulate Chromium omitting user-select: none line-number spans.
      toString: () => 'const x = 1',
    } as unknown as Selection

    expect(selectionTextInContainer(sel, root)).toBe('const x = 1')
  })

  it('falls back to getRangeAt when getComposedRanges returns empty', () => {
    const root = mount('<p class="block">fallback text</p>')
    const range = document.createRange()
    range.selectNodeContents(root.firstElementChild!)
    const sel = {
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: root.firstElementChild!.firstChild,
      focusNode: root.firstElementChild!.firstChild,
      toString: () => 'fallback text',
      getRangeAt: () => range,
      getComposedRanges: () => [],
    } as unknown as Selection

    expect(selectionRangesInContainer(sel, root)).toEqual([range])
    expect(selectionTextInContainer(sel, root)).toBe('fallback text')
  })

  it('collects rects across resolved composed shadow ranges', () => {
    const root = mount('')
    const { shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code><div data-content><div data-line>hello</div></div></code></pre>',
    )
    const textNode = shadow.querySelector('[data-line]')!.firstChild as Text
    const rect = {
      left: 10,
      right: 60,
      top: 20,
      bottom: 40,
    } as DOMRect
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [rect],
    })
    try {
      const sel = stubComposedSelection([
        {
          startContainer: textNode,
          startOffset: 0,
          endContainer: textNode,
          endOffset: 5,
          collapsed: false,
        } as StaticRange,
      ])
      expect(selectionClientRectsInContainer(sel, root)).toEqual([rect])
    }
    finally {
      Reflect.deleteProperty(Range.prototype, 'getClientRects')
    }
  })

  it('falls back to Safari 17 variadic getComposedRanges(...shadowRoots) on TypeError and to getRangeAt if both throw', () => {
    const root = mount('<p class="block">fallback</p>')
    const { shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code><div data-content><div data-line>safari shadow</div></div></code></pre>',
    )
    const shadowText = shadow.querySelector('[data-line]')!.firstChild as Text
    const variadicSel = {
      isCollapsed: true,
      rangeCount: 0,
      anchorNode: null,
      focusNode: null,
      toString: () => '',
      getComposedRanges: vi.fn((...args: unknown[]) => {
        if (args.length === 1 && !(args[0] instanceof ShadowRoot))
          throw new TypeError('Argument 1 is not a ShadowRoot')
        expect(args).toContain(shadow)
        return [
          {
            startContainer: shadowText,
            startOffset: 0,
            endContainer: shadowText,
            endOffset: shadowText.data.length,
            collapsed: false,
          } as StaticRange,
        ]
      }),
    } as unknown as Selection

    expect(selectionTextInContainer(variadicSel, root)).toBe('safari shadow')

    const lightRange = document.createRange()
    lightRange.selectNodeContents(root.querySelector('p')!)
    const throwingSel = {
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: root.querySelector('p')!.firstChild,
      focusNode: root.querySelector('p')!.firstChild,
      toString: () => 'fallback',
      getRangeAt: () => lightRange,
      getComposedRanges: () => {
        throw new TypeError('unsupported')
      },
    } as unknown as Selection

    expect(selectionTextInContainer(throwingSel, root)).toBe('fallback')
  })

  it('rejects multi-range selections partially outside container and whitespace-only Selection.toString() false negatives', () => {
    const inside = mount('<p class="block">inside text</p>')
    const outside = mount('<p class="block">outside secret</p>')
    const rInside = document.createRange()
    rInside.selectNodeContents(inside.firstElementChild!)
    const rOutside = document.createRange()
    rOutside.selectNodeContents(outside.firstElementChild!)

    const partialMulti = {
      isCollapsed: false,
      rangeCount: 2,
      anchorNode: inside.firstElementChild!.firstChild,
      focusNode: outside.firstElementChild!.firstChild,
      getRangeAt: (i: number) => (i === 0
        ? rInside
        : rOutside),
      toString: () => 'inside textoutside secret',
    } as unknown as Selection
    vi.spyOn(window, 'getSelection').mockReturnValue(partialMulti)

    expect(selectionInside(inside)).toBeNull()
    expect(selectionTextInContainer(partialMulti, inside)).toBe('')

    // Under user-select: none, Selection.toString() can return whitespace while
    // the live range covers real text; selectionInside must read the ranges.
    const whitespaceNativeSel = {
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: inside.firstElementChild!.firstChild,
      focusNode: inside.firstElementChild!.firstChild,
      getRangeAt: () => rInside,
      toString: () => '   ',
    } as unknown as Selection
    vi.spyOn(window, 'getSelection').mockReturnValue(whitespaceNativeSel)

    expect(selectionInside(inside)).toBe(whitespaceNativeSel)
    expect(selectionTextInContainer(whitespaceNativeSel, inside)).toBe('inside text')
  })

  it('checks selectionInside without cloning Shadow DOM ranges via cloneContents', () => {
    const root = mount('')
    const { host, shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code><div data-content><div data-line><span>const fast = true</span></div></div></code></pre>',
    )
    const content = shadow.querySelector('[data-content]')!
    stubComposedSelection([
      {
        startContainer: content,
        startOffset: 0,
        endContainer: content,
        endOffset: content.childNodes.length,
        collapsed: false,
      } as StaticRange,
    ], { anchorNode: host, focusNode: host })

    const cloneSpy = vi.spyOn(Range.prototype, 'cloneContents')
    expect(selectionInside(root)).not.toBeNull()
    expect(cloneSpy).not.toHaveBeenCalled()
  })

  it('skips DOM walks on truly empty type=None selections while still resolving WebKit shadow-only selections', () => {
    const root = mount('<p class="block">prose</p>')
    const { host, shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code><div data-content><div data-line>shadow text</div></div></code></pre>',
    )
    const lineText = shadow.querySelector('[data-line]')!.firstChild as Text

    const walkerSpy = vi.spyOn(document, 'createTreeWalker')
    const emptyNoneSel = {
      type: 'None',
      isCollapsed: true,
      rangeCount: 0,
      anchorNode: null,
      focusNode: null,
      toString: () => '',
      getComposedRanges: vi.fn(() => []),
    } as unknown as Selection
    expect(resolveSelectionInContainer(emptyNoneSel, root)).toEqual({ ranges: [], touchesShadow: false })
    expect(walkerSpy).not.toHaveBeenCalled()

    // WebKit/jsdom shadow-only selection where `type === 'None'` but `getComposedRanges`
    // yields a retargeted range on empty probe and the real shadow range when given `shadowRoots`.
    const shadowNoneSel = {
      type: 'None',
      isCollapsed: true,
      rangeCount: 0,
      anchorNode: null,
      focusNode: null,
      toString: () => '',
      getComposedRanges: vi.fn((opts?: { shadowRoots?: ShadowRoot[] }) => {
        if (opts?.shadowRoots?.includes(shadow)) {
          return [
            {
              startContainer: lineText,
              startOffset: 0,
              endContainer: lineText,
              endOffset: lineText.data.length,
              collapsed: false,
            } as StaticRange,
          ]
        }
        return [
          {
            startContainer: root,
            startOffset: 1,
            endContainer: host,
            endOffset: 0,
            collapsed: true,
          } as StaticRange,
        ]
      }),
    } as unknown as Selection
    expect(selectionTextInContainer(shadowNoneSel, root)).toBe('shadow text')
  })

  it('falls back to the ShadowRoot when a cross-root selection lands in a shadow tree without [data-content]', () => {
    const root = mount('<p class="block">Before</p><div id="slot"></div>')
    const { shadow } = mountPierreShadow(
      root.querySelector('#slot')!,
      '<style>.err { color: red; }</style><div data-error-wrapper>Render failed</div>',
    )
    const beforeText = root.querySelector('p')!.firstChild as Text
    const errText = shadow.querySelector('[data-error-wrapper]')!.firstChild as Text
    const sel = stubComposedSelection([
      {
        startContainer: beforeText,
        startOffset: 0,
        endContainer: errText,
        endOffset: errText.data.length,
        collapsed: false,
      } as StaticRange,
    ])

    expect(selectionTextInContainer(sel, root)).toBe('Before\nRender failed')
  })

  it('skips aria-hidden pre-paint shadow hosts when collecting shadow roots and expanding selections', () => {
    const root = mount('<p class="block">Plain visible text</p><div id="prepaint"></div><p class="block">After</p>')
    const { host } = mountPierreShadow(
      root.querySelector('#prepaint')!,
      '<svg></svg><pre></pre>',
    )
    host.setAttribute('aria-hidden', 'true')

    expect(collectShadowRoots(root)).toEqual([])

    const range = document.createRange()
    range.setStart(root.querySelector('p')!.firstChild!, 0)
    range.setEnd(root.querySelectorAll('p')[1]!.firstChild!, 5)
    const sel = stubComposedSelection([
      {
        startContainer: range.startContainer,
        startOffset: range.startOffset,
        endContainer: range.endContainer,
        endOffset: range.endOffset,
        collapsed: false,
      } as StaticRange,
    ])
    const resolved = resolveSelectionInContainer(sel, root)
    expect(resolved.touchesShadow).toBe(false)
    expect(resolved.ranges).toHaveLength(1)
  })

  it('preserves leading and interior empty lines when serializing plain code lines and skips aria-hidden chrome', () => {
    const root = mount(
      '<div class="grid">'
      + '<div><div data-gutter=""><span>1</span></div><div data-plain-line="">\n</div></div>'
      + '<div><div aria-hidden="true"></div><div data-plain-line="">alpha</div></div>'
      + '<div><div data-gutter=""><span>3</span></div><div data-plain-line="">\n</div></div>'
      + '<div><div aria-hidden="true"></div><div aria-hidden="true"></div><div data-gutter=""><span>4</span></div><div data-plain-line="">beta</div></div>'
      + '</div>',
    )
    expect(serializePierreNodeText(root.firstElementChild!)).toBe('\nalpha\n\nbeta')
  })

  it('skips [data-selection-skip] chrome and [inert] slides while allowing selections inside selectable Mermaid SVGs', () => {
    const root = mount(
      '<p>Before</p>'
      + '<div data-selection-skip="">Diagram Source 1 / 3</div>'
      + '<div inert="">Hidden slide text</div>'
      + '<svg data-selectable-svg=""><text>Flow Node</text></svg>'
      + '<svg><text>Icon Label</text></svg>'
      + '<p>After</p>',
    )

    // Serializing across chrome + inert + SVGs excludes chrome, inert slide, and bare icon SVG,
    // while keeping selectable Mermaid SVG text.
    const serialized = serializePierreNodeText(root)
    expect(serialized).toContain('Before')
    expect(serialized).toContain('Flow Node')
    expect(serialized).toContain('After')
    expect(serialized).not.toContain('Diagram Source')
    expect(serialized).not.toContain('Hidden slide text')
    expect(serialized).not.toContain('Icon Label')

    // Selection strictly inside <svg data-selectable-svg=""><text>Flow Node</text></svg>
    // must count as non-whitespace selectable text (for Quote popover & textSelectionActive).
    const svgText = root.querySelector('svg[data-selectable-svg] text')!.firstChild as Text
    const svgSel = stubComposedSelection([
      {
        startContainer: svgText,
        startOffset: 0,
        endContainer: svgText,
        endOffset: svgText.data.length,
        collapsed: false,
      } as StaticRange,
    ], {
      anchorNode: svgText,
      focusNode: svgText,
      toString: () => 'Flow Node',
    })
    const resolvedSvg = resolveSelectionInContainer(svgSel, root)
    expect(resolvedSelectionHasText(svgSel, resolvedSvg)).toBe(true)

    // Selection strictly inside bare icon <svg> still returns false.
    const iconText = root.querySelector('svg:not([data-selectable-svg]) text')!.firstChild as Text
    const iconSel = stubComposedSelection([
      {
        startContainer: iconText,
        startOffset: 0,
        endContainer: iconText,
        endOffset: iconText.data.length,
        collapsed: false,
      } as StaticRange,
    ], {
      anchorNode: iconText,
      focusNode: iconText,
      toString: () => 'Icon Label',
    })
    const resolvedIcon = resolveSelectionInContainer(iconSel, root)
    expect(resolvedSelectionHasText(iconSel, resolvedIcon)).toBe(false)
  })
})
