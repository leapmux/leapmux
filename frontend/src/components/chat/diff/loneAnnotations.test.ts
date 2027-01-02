import { describe, expect, it } from 'vitest'
import { markLoneAnnotations } from './loneAnnotations'

function diffHost(type: 'split' | 'unified', deletions: string, additions: string): HTMLElement {
  const host = document.createElement('div')
  host.attachShadow({ mode: 'open' }).innerHTML = `<pre data-diff-type="${type}"><code data-deletions>${deletions}</code><code data-additions>${additions}</code></pre>`
  return host
}

function cell(row: string, slot?: string): string {
  return `<div data-line-annotation="${row}"><div data-annotation-content>${slot ? `<slot name="${slot}"></slot>` : ''}</div></div>`
}

function marked(host: HTMLElement): (string | null)[] {
  return [...host.shadowRoot!.querySelectorAll('[data-lone-annotation] slot')].map(slot => slot.getAttribute('name'))
}

describe('markLoneAnnotations', () => {
  it('marks an annotation whose row is empty in the other half', () => {
    const host = diffHost('split', cell('0,3') + cell('0,7', 'old-7'), cell('0,3', 'new-3') + cell('0,7'))
    markLoneAnnotations(host)
    expect(marked(host)).toEqual(['old-7', 'new-3'])
  })

  it('marks neither annotation of a row with one in each half', () => {
    const host = diffHost('split', cell('0,3', 'old-3'), cell('0,3', 'new-3'))
    markLoneAnnotations(host)
    expect(marked(host)).toEqual([])
  })

  it('removes the mark when the other half gets an annotation', () => {
    const host = diffHost('split', cell('0,3'), cell('0,3', 'new-3'))
    markLoneAnnotations(host)
    expect(marked(host)).toEqual(['new-3'])
    host.shadowRoot!.querySelector('[data-deletions] [data-annotation-content]')!.innerHTML = '<slot name="old-3"></slot>'
    markLoneAnnotations(host)
    expect(marked(host)).toEqual([])
  })

  it('marks nothing in a unified diff or before the first render', () => {
    const host = diffHost('unified', '', cell('0,3', 'new-3'))
    markLoneAnnotations(host)
    expect(marked(host)).toEqual([])
    expect(() => markLoneAnnotations(document.createElement('div'))).not.toThrow()
  })
})
