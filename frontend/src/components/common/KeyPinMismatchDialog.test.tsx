import { fireEvent, render, screen } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { keyFingerprintHex } from '~/lib/fingerprint'
import { testKeyPinHex } from '~/test-support/keyPins'
import { KeyPinMismatchDialog } from './KeyPinMismatchDialog'

// jsdom does not implement the native dialog methods. These spies keep the open
// attribute and the close event consistent, so mounting and dismissing match a
// browser.
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  })
})

describe('KeyPinMismatchDialog', () => {
  const expectedKey = testKeyPinHex('10')
  const announcedKey = testKeyPinHex('11')
  const renderDialog = (resolve: (decision: 'accept' | 'reject') => void) =>
    render(() => (
      <KeyPinMismatchDialog
        workerId="w-1"
        expectedPublicKeyHex={expectedKey}
        actualPublicKeyHex={announcedKey}
        expectedSource="browser-pin"
        resolve={resolve}
      />
    ))

  it('shows both full key bundles and their SHA-256 digests', () => {
    renderDialog(() => {})
    // A Worker that runs as a service has no console, so the dialog must state
    // the command that prints its digest.
    expect(screen.getByTestId('key-pin-mismatch-dialog')).toHaveTextContent(
      'Before you accept the key, run this command directly on the Worker machine.',
    )
    expect(screen.getByText('leapmux daemon worker status')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Copy' })).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Run in Terminal' })).toBeNull()
    expect(screen.getByTestId('expected-public-key')).toHaveTextContent(expectedKey)
    expect(screen.getByTestId('actual-public-key')).toHaveTextContent(announcedKey)
    expect(screen.getByTestId('expected-fingerprint')).toHaveTextContent(keyFingerprintHex(expectedKey))
    expect(screen.getByTestId('actual-fingerprint')).toHaveTextContent(keyFingerprintHex(announcedKey))
  })

  it('explains when the expected key came from a tunnel operation', () => {
    render(() => (
      <KeyPinMismatchDialog
        workerId="w-1"
        expectedPublicKeyHex={expectedKey}
        actualPublicKeyHex={announcedKey}
        expectedSource="tunnel-expectation"
        resolve={() => {}}
      />
    ))
    expect(screen.getByTestId('key-pin-mismatch-dialog')).toHaveTextContent('key expected by this tunnel operation')
  })

  it('resolves reject on a click', () => {
    const resolve = vi.fn()
    renderDialog(resolve)

    fireEvent.click(screen.getByTestId('key-pin-reject'))
    expect(resolve).toHaveBeenCalledWith('reject')
  })

  it('resolves reject when the dialog is dismissed', () => {
    const resolve = vi.fn()
    renderDialog(resolve)

    fireEvent(screen.getByTestId('key-pin-mismatch-dialog'), new Event('close'))
    expect(resolve).toHaveBeenCalledWith('reject')
  })

  it('resolves accept only on the confirmation click', () => {
    const resolve = vi.fn()
    renderDialog(resolve)

    fireEvent.click(screen.getByTestId('key-pin-accept'))
    expect(resolve).not.toHaveBeenCalled()

    fireEvent.click(screen.getByTestId('key-pin-accept'))
    expect(resolve).toHaveBeenCalledWith('accept')
  })
})
