import { afterEach, describe, expect, it } from 'vitest'
import { siteText } from './siteText'

describe('siteText', () => {
  afterEach(() => {
    delete window.__lmText
  })

  it('shows the English text on an English page', () => {
    expect(siteText('Zoom In')).toBe('Zoom In')
  })

  it('shows the text of the page, and English for a text that the page does not hold', () => {
    window.__lmText = { 'Zoom In': '확대' }
    expect(siteText('Zoom In')).toBe('확대')
    expect(siteText('Zoom Out')).toBe('Zoom Out')
  })
})
