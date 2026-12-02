import { beforeEach, describe, expect, it } from 'vitest'
import {
  _collectSyntaxStylesForTest,
  _resetSyntaxStyleClassesForTest,
  collectNewSyntaxStyles,
  ensureSyntaxStyleRules,
  isSyntaxStyleClassName,
  recordSyntaxStyle,
  syntaxStyleClassName,
  syntaxStyleDecl,
  syntaxStylesUsedBy,
} from './syntaxStyleClass'

beforeEach(() => {
  _resetSyntaxStyleClassesForTest()
})

function styleElement(): HTMLStyleElement | null {
  return document.querySelector('style[data-syntax-style-classes]')
}

function injectedRules(): Array<{ selector: string, light: string, dark: string }> {
  const el = styleElement()
  if (!el?.sheet)
    return []
  return Array.from(el.sheet.cssRules).map((rule) => {
    const styleRule = rule as CSSStyleRule
    return {
      selector: styleRule.selectorText,
      light: styleRule.style.getPropertyValue('--hls-light').trim(),
      dark: styleRule.style.getPropertyValue('--hls-dark').trim(),
    }
  })
}

describe('collectNewSyntaxStyles', () => {
  it('hands each declaration over exactly once', () => {
    recordSyntaxStyle('--hls-light:#111')
    const first = collectNewSyntaxStyles()
    expect(Object.values(first)).toEqual(['--hls-light:#111'])

    expect(Object.values(_collectSyntaxStylesForTest())).toEqual(['--hls-light:#111'])
    expect(collectNewSyntaxStyles()).toEqual({})
  })

  it('reports only declarations recorded since the last take', () => {
    recordSyntaxStyle('--hls-light:#111')
    collectNewSyntaxStyles()

    recordSyntaxStyle('--hls-light:#222')
    recordSyntaxStyle('--hls-light:#333')
    expect(Object.values(collectNewSyntaxStyles()).sort())
      .toEqual(['--hls-light:#222', '--hls-light:#333'])
    expect(Object.keys(_collectSyntaxStylesForTest())).toHaveLength(3)
  })

  it('is empty once a declaration repeats', () => {
    recordSyntaxStyle('--hls-light:#111')
    collectNewSyntaxStyles()
    for (let i = 0; i < 5; i++)
      recordSyntaxStyle('--hls-light:#111')
    expect(collectNewSyntaxStyles()).toEqual({})
  })

  it('ignores an empty declaration', () => {
    expect(recordSyntaxStyle('')).toBeUndefined()
    expect(collectNewSyntaxStyles()).toEqual({})
  })

  it('reports a declaration again after reset', () => {
    recordSyntaxStyle('--hls-light:#111')
    collectNewSyntaxStyles()
    _resetSyntaxStyleClassesForTest()

    recordSyntaxStyle('--hls-light:#111')
    expect(Object.values(collectNewSyntaxStyles())).toEqual(['--hls-light:#111'])
  })
})

describe('syntaxStyleDecl', () => {
  it('passes a string style through unchanged', () => {
    expect(syntaxStyleDecl('--hls-light:#24292E;--hls-dark:#E1E4E8'))
      .toBe('--hls-light:#24292E;--hls-dark:#E1E4E8')
  })

  it('serializes an object style into key:value;key:value form', () => {
    expect(syntaxStyleDecl({ '--hls-light': '#24292E', '--hls-dark': '#E1E4E8' }))
      .toBe('--hls-light:#24292E;--hls-dark:#E1E4E8')
  })

  it('returns empty for an empty style object', () => {
    expect(syntaxStyleDecl({})).toBe('')
  })
})

describe('syntaxStyleClassName', () => {
  it('is deterministic and hl-prefixed', () => {
    const name = syntaxStyleClassName('--hls-light:#abc')
    expect(name).toBe(syntaxStyleClassName('--hls-light:#abc'))
    expect(name).toMatch(/^hl-[0-9a-f]{8}-[0-9a-z]+$/)
  })

  it('folds declaration length into the class name', () => {
    expect(syntaxStyleClassName('a')).toMatch(/-1$/)
    expect(syntaxStyleClassName('ab')).toMatch(/-2$/)
  })
})

describe('recordSyntaxStyle', () => {
  it('mints a class, injects its rule once, and is idempotent', () => {
    const name = recordSyntaxStyle('--hls-light:#abc;--hls-dark:#def')
    expect(name).toBe(syntaxStyleClassName('--hls-light:#abc;--hls-dark:#def'))
    expect(recordSyntaxStyle('--hls-light:#abc;--hls-dark:#def')).toBe(name)
    const rules = injectedRules()
    expect(rules).toHaveLength(1)
    expect(rules[0]?.selector).toBe(`.${name}`)
    expect(rules[0]?.light).toBe('#abc')
    expect(rules[0]?.dark).toBe('#def')
  })

  it('injects via CSSOM insertRule rather than textContent', () => {
    const name = recordSyntaxStyle('--hls-light:#abc')!
    const el = styleElement()!
    expect(el.textContent).toBe('')
    expect(el.sheet!.cssRules).toHaveLength(1)
    expect((el.sheet!.cssRules[0] as CSSStyleRule).selectorText).toBe(`.${name}`)
  })

  it('drops an unparsable multi-rule declaration without throwing', () => {
    expect(() => recordSyntaxStyle('--hls-light:#111} .injected{color:red')).not.toThrow()
    expect(injectedRules()).toHaveLength(0)
  })

  it('returns undefined for the empty declaration and injects nothing', () => {
    expect(recordSyntaxStyle('')).toBeUndefined()
    expect(styleElement()).toBeNull()
  })
})

describe('ensureSyntaxStyleRules', () => {
  it('injects rules for a worker-shipped dictionary, skipping already-known classes', () => {
    const known = recordSyntaxStyle('--hls-light:#111')!
    const foreign = syntaxStyleClassName('--hls-light:#222')
    ensureSyntaxStyleRules({
      [known]: '--hls-light:#111',
      [foreign]: '--hls-light:#222',
    })
    const rules = injectedRules()
    const bySelector = new Map(rules.map(r => [r.selector, r.light]))
    expect(bySelector.get(`.${known}`)).toBe('#111')
    expect(bySelector.get(`.${foreign}`)).toBe('#222')
    expect(rules).toHaveLength(2)

    ensureSyntaxStyleRules({ [foreign]: '--hls-light:#222' })
    expect(injectedRules()).toHaveLength(2)
  })

  it('injects every new rule in a dictionary once and skips unparsable entries', () => {
    const a = syntaxStyleClassName('--hls-light:#a1')
    const b = syntaxStyleClassName('--hls-light:#b2')
    const bad = syntaxStyleClassName('} .evil { color: red')
    ensureSyntaxStyleRules({
      [a]: '--hls-light:#a1',
      [b]: '--hls-light:#b2',
      [bad]: '} .evil { color: red',
    })
    const rules = injectedRules()
    expect(rules).toHaveLength(2)
    const bySelector = new Map(rules.map(r => [r.selector, r.light]))
    expect(bySelector.get(`.${a}`)).toBe('#a1')
    expect(bySelector.get(`.${b}`)).toBe('#b2')
  })
})

describe('isSyntaxStyleClassName', () => {
  it('accepts every name that syntaxStyleClassName mints', () => {
    for (const decl of ['a', '--hls-light:#abc', '--hls-light:#24292E;--hls-dark:#E1E4E8'])
      expect(isSyntaxStyleClassName(syntaxStyleClassName(decl))).toBe(true)
  })

  it('rejects names of other forms', () => {
    for (const name of [
      '',
      'line',
      'highlights',
      'sk-00000000-1',
      'hl-abc-1',
      'hl-0000000G-1',
      'hl-00000000-',
      'xhl-00000000-1',
      'hl-00000000-1 x',
    ]) {
      expect(isSyntaxStyleClassName(name)).toBe(false)
    }
  })
})

describe('syntaxStylesUsedBy', () => {
  function span(classes: string): string {
    return `<span class="${classes}">x</span>`
  }

  it('returns declarations shipped by earlier worker replies', () => {
    const a = syntaxStyleClassName('--hls-light:#a1')
    const b = syntaxStyleClassName('--hls-light:#b2')
    ensureSyntaxStyleRules({ [a]: '--hls-light:#a1' })
    ensureSyntaxStyleRules({ [b]: '--hls-light:#b2' })

    const html = `<pre class="highlights"><code>${span(a)}${span(b)}${span(a)}</code></pre>`

    expect(syntaxStylesUsedBy(html)).toEqual({
      [a]: '--hls-light:#a1',
      [b]: '--hls-light:#b2',
    })
  })

  it('returns declarations recorded on this thread', () => {
    const name = recordSyntaxStyle('--hls-light:#abc')!
    expect(syntaxStylesUsedBy(span(name))).toEqual({ [name]: '--hls-light:#abc' })
  })

  it('reads a token-style class among other classes', () => {
    const name = recordSyntaxStyle('--hls-light:#abc')!
    expect(syntaxStylesUsedBy(span(`line  ${name}`))).toEqual({ [name]: '--hls-light:#abc' })
  })

  it('returns an empty dictionary for HTML without token-style classes', () => {
    expect(syntaxStylesUsedBy('')).toEqual({})
    expect(syntaxStylesUsedBy('<p>hl-00000000-1 in text</p>')).toEqual({})
    expect(syntaxStylesUsedBy(span('line highlights'))).toEqual({})
  })

  it('reads only the class attribute, not attributes ending in class', () => {
    const name = recordSyntaxStyle('--hls-light:#abc')!
    const unknown = syntaxStyleClassName('--hls-light:#def')
    expect(syntaxStylesUsedBy(`<span data-class="${unknown}" class="${name}">x</span>`))
      .toEqual({ [name]: '--hls-light:#abc' })
  })

  it('returns undefined when any used class lacks a known declaration', () => {
    const known = recordSyntaxStyle('--hls-light:#abc')!
    const unknown = syntaxStyleClassName('--hls-light:#def')
    expect(syntaxStylesUsedBy(`${span(known)}${span(unknown)}`)).toBeUndefined()
  })
})

describe('_collectSyntaxStylesForTest', () => {
  it('snapshots every recorded declaration keyed by class name', () => {
    const a = recordSyntaxStyle('--hls-light:#a')!
    const b = recordSyntaxStyle('--hls-light:#b')!
    expect(_collectSyntaxStylesForTest()).toEqual({
      [a]: '--hls-light:#a',
      [b]: '--hls-light:#b',
    })
  })
})
