import { afterEach, describe, expect, it } from 'vitest'
import { composedTextContent, queryAllComposed, queryComposed } from './shadowDomQueries'

afterEach(() => {
  document.body.innerHTML = ''
})

describe('shadowDomQueries', () => {
  it('returns the first match in depth-first composed tree order matching queryAllComposed[0]', () => {
    const root = document.createElement('div')
    const host = document.createElement('diffs-container')
    const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
    shadow.innerHTML = '<span class="hit" data-id="shadow-first">from shadow</span>'
    const lightLater = document.createElement('span')
    lightLater.className = 'hit'
    lightLater.dataset.id = 'light-second'
    lightLater.textContent = 'from light'
    root.append(host, lightLater)
    document.body.append(root)

    const all = queryAllComposed(root, '.hit')
    expect(all.map(el => el.dataset.id)).toEqual(['shadow-first', 'light-second'])
    expect(queryComposed(root, '.hit')).toBe(all[0])
    expect(composedTextContent(root)).toBe('from shadowfrom light')
  })
})
