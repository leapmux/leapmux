import { render, screen, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { copyTextToClipboard } from '~/lib/clipboard'
import { KeyMaterial, KeyMaterialValue, tokenizeKeyMaterial } from './KeyMaterial'

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn(async () => true),
}))

describe('KeyMaterial', () => {
  it('renders adjacent four-character groups and copies the exact source', async () => {
    const key = '1234AbCd890xyz=='
    render(() => <KeyMaterial label="Public key" copyLabel="Copy public key" value={key} testId="key" scrollable />)
    const code = screen.getByTestId('key')
    expect([
      ...code.querySelectorAll('span'),
    ].map(span => span.textContent)).toEqual([
      '1234',
      'AbCd',
      '890x',
      'yz==',
    ])
    expect(code.querySelector('wbr')).toBeNull()
    expect(code.textContent).toBe(key)
    expect(screen.getByRole('region', { name: 'Public key' })).toContainElement(code)
    expect([
      ...code.querySelectorAll('[data-key-material-group]'),
    ].map(group => group.getAttribute('data-key-material-group'))).toEqual([
      'a',
      'b',
      'a',
      'b',
    ])
    screen.getByRole('button', { name: 'Copy public key' }).click()
    expect(copyTextToClipboard).toHaveBeenCalledExactlyOnceWith(key)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument())
  })

  it('preserves the OpenSSH prefix and base64 alphabet', () => {
    const fingerprint = 'SHA256:An+b/aqX'
    render(() => <KeyMaterialValue value={fingerprint} testId="fingerprint" />)
    const code = screen.getByTestId('fingerprint')
    expect([
      ...code.querySelectorAll('span'),
    ].map(span => span.textContent)).toEqual([
      'SHA256:',
      'An+b',
      '/aqX',
    ])
    expect(code.querySelector('wbr')).toBeNull()
    expect(code.textContent).toBe(fingerprint)
    expect([
      ...code.querySelectorAll('span'),
    ].map(span => span.getAttribute('data-key-material-group'))).toEqual([
      null,
      'a',
      'b',
    ])
  })
})

describe('tokenizeKeyMaterial', () => {
  it('returns no parts for an empty value', () => {
    expect(tokenizeKeyMaterial('')).toEqual([])
  })

  it('keeps whitespace neutral without changing the positional color', () => {
    expect(tokenizeKeyMaterial('1234 5678\n90')).toEqual([
      { text: '1234', group: 'a', gapAfter: false },
      { text: ' ', group: null, gapAfter: false },
      { text: '5678', group: 'b', gapAfter: false },
      { text: '\n', group: null, gapAfter: false },
      { text: '90', group: 'a', gapAfter: false },
    ])
  })

  it('adds a visual gap only between adjacent content groups', () => {
    expect(tokenizeKeyMaterial('abcde')).toEqual([
      { text: 'abcd', group: 'a', gapAfter: true },
      { text: 'e', group: 'b', gapAfter: false },
    ])
  })
})
