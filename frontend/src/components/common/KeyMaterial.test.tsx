import { render, screen, waitFor } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { copyTextToClipboard } from '~/lib/clipboard'
import { KeyMaterial, KeyMaterialValue } from './KeyMaterial'

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn(async () => true),
}))

describe('KeyMaterial', () => {
  it('renders adjacent four-character groups and copies the exact source', async () => {
    const key = '1234AbCd890xyz=='
    render(() => <KeyMaterial label="Public key" copyLabel="Copy public key" value={key} testId="key" />)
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
  })
})
