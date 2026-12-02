import { afterEach, describe, expect, it } from 'vitest'
import { mountPierreShadow } from '~/test-support/shadowDomQueries'
import { queryDiffChangeElements } from './diffChangeQuery'

describe('queryDiffChangeElements', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('collects change elements when passed a diffs-container host directly', () => {
    const wrapper = document.createElement('div')
    const { host } = mountPierreShadow(
      wrapper,
      '<pre data-diff data-diff-type="unified">'
      + '<code data-code><div data-line="1" data-line-type="change-deletion">old</div>'
      + '<div data-line="1" data-line-type="change-addition">new</div></code>'
      + '</pre>',
    )

    expect(queryDiffChangeElements(host).map(el => el.textContent)).toEqual(['old', 'new'])
  })

  it('falls back to DOM order when split data-line-index values are malformed', () => {
    for (const badIndex of ['0', '0,', '0,abc', '0,-1', '0,1.5']) {
      const wrapper = document.createElement('div')
      mountPierreShadow(
        wrapper,
        '<pre data-diff data-diff-type="split">'
        + `<code data-deletions><div data-line="1" data-line-index="${badIndex}" data-line-type="change-deletion">del</div></code>`
        + '<code data-additions><div data-line="1" data-line-index="1,0" data-line-type="change-addition">add</div></code>'
        + '</pre>',
      )

      expect(queryDiffChangeElements(wrapper).map(el => el.textContent)).toEqual(['del', 'add'])
    }
  })

  it('handles single-sided split diffs and empty containers', () => {
    const wrapper = document.createElement('div')
    expect(queryDiffChangeElements(wrapper)).toEqual([])

    mountPierreShadow(
      wrapper,
      '<pre data-diff data-diff-type="split">'
      + '<code data-deletions></code>'
      + '<code data-additions><div data-line="1" data-line-index="0,0" data-line-type="change-addition">added</div></code>'
      + '</pre>',
    )
    expect(queryDiffChangeElements(wrapper).map(el => el.textContent)).toEqual(['added'])
  })
})
