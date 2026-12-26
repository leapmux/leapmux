import type { UntrustedLinkConfirmRequest } from '~/lib/untrustedLinks'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { UntrustedLinkDialog } from './UntrustedLinkDialog'

// jsdom does not implement the native <dialog> API. Keep the `open` attribute
// and the `close` event consistent, so Dialog's mount and cleanup behave as
// they do in a browser.
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  })
})

function requestOf(overrides: Partial<UntrustedLinkConfirmRequest> = {}): UntrustedLinkConfirmRequest {
  return {
    uri: 'https://evil.example/steal',
    label: 'Click here',
    insecure: false,
    labelMismatch: true,
    misleadingLabel: null,
    ...overrides,
  }
}

describe('terminal link dialog', () => {
  it('shows both the text and the address, so the reader can compare them', () => {
    render(() => <UntrustedLinkDialog request={requestOf()} onResolve={() => {}} />)

    expect(screen.getByTestId('untrusted-link-shown')).toHaveTextContent('Click here')
    expect(screen.getByTestId('untrusted-link-target')).toHaveTextContent('https://evil.example/steal')
  })

  it('names the deception when the text is an address of its own', () => {
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({ label: 'https://good.example', misleadingLabel: 'https://good.example' })}
        onResolve={() => {}}
      />
    ))

    expect(screen.getByText('The link text looks like an address. It is not the address that this link opens.')).toBeInTheDocument()
  })

  it('states the plainer reason when the text is not an address', () => {
    render(() => <UntrustedLinkDialog request={requestOf()} onResolve={() => {}} />)

    expect(screen.getByText('The link text does not name the address that it opens.')).toBeInTheDocument()
  })

  it('warns about the missing encryption, and drops the text row when there is none', () => {
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({
          uri: 'http://example.test/',
          label: '',
          labelMismatch: false,
          insecure: true,
        })}
        onResolve={() => {}}
      />
    ))

    expect(screen.getByText('This address is not encrypted.')).toBeInTheDocument()
    expect(screen.getByText(/travels unencrypted/)).toBeInTheDocument()
    expect(screen.queryByTestId('untrusted-link-shown')).not.toBeInTheDocument()
  })

  it('resolves approved decision on open and false on cancel', () => {
    const onResolve = vi.fn()
    render(() => <UntrustedLinkDialog request={requestOf()} onResolve={onResolve} />)

    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({ approved: true })

    fireEvent.click(screen.getByTestId('untrusted-link-cancel'))
    expect(onResolve).toHaveBeenLastCalledWith({ approved: false })
  })

  it('leaves a prose label unarmed: it states no destination to misstate', () => {
    const onResolve = vi.fn()
    render(() => <UntrustedLinkDialog request={requestOf()} onResolve={onResolve} />)

    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({ approved: true })
  })

  it('arms the open button for a plaintext address too', () => {
    const onResolve = vi.fn()
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({
          uri: 'http://foo.test/bar',
          label: 'foo.test/bar',
          labelMismatch: false,
          insecure: true,
        })}
        onResolve={onResolve}
      />
    ))

    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({ approved: true })
  })

  it('arms the open button for the deceptive case', () => {
    const onResolve = vi.fn()
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({ label: 'https://good.example', misleadingLabel: 'https://good.example' })}
        onResolve={onResolve}
      />
    ))

    // ConfirmButton takes two clicks: the first only arms it, so a reader who
    // clicks through the prompt still stops once before a deceptive link opens.
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).not.toHaveBeenCalled()

    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({ approved: true })
  })

  it('offers exact host, parent wildcard, and global disable options for a subdomain https link', () => {
    const onResolve = vi.fn()
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({ uri: 'https://review.acme.example/pull/472', label: 'PR #472' })}
        onResolve={onResolve}
      />
    ))

    expect(screen.queryByTestId('untrusted-link-remember-scope')).not.toBeInTheDocument()

    // Checking "Don't ask again" defaults to the exact host.
    fireEvent.click(screen.getByTestId('untrusted-link-remember'))
    expect(screen.getByTestId('untrusted-link-remember-scope')).toBeInTheDocument()
    expect(screen.getByTestId('untrusted-link-scope-exact')).toBeChecked()
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenLastCalledWith({
      approved: true,
      trust: { kind: 'domains', patterns: ['review.acme.example'] },
    })

    // Choosing wildcard emits the strict parent wildcard pattern.
    fireEvent.click(screen.getByTestId('untrusted-link-scope-wildcard'))
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenLastCalledWith({
      approved: true,
      trust: { kind: 'domains', patterns: ['*.acme.example'] },
    })

    // Choosing global disable emits disable-all.
    fireEvent.click(screen.getByTestId('untrusted-link-scope-all'))
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenLastCalledWith({
      approved: true,
      trust: { kind: 'disable-all' },
    })

    // Cancelling never emits a trust action even while "Don't ask again" is checked.
    fireEvent.click(screen.getByTestId('untrusted-link-cancel'))
    expect(onResolve).toHaveBeenLastCalledWith({ approved: false })

    // Unchecking "Don't ask again" reverts Open Link to a one-time approval with no trust action.
    fireEvent.click(screen.getByTestId('untrusted-link-remember'))
    expect(screen.queryByTestId('untrusted-link-remember-scope')).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenLastCalledWith({ approved: true })
  })

  it('adds both apex and wildcard patterns when choosing wildcard on an apex domain', () => {
    const onResolve = vi.fn()
    render(() => (
      <UntrustedLinkDialog
        request={requestOf({ uri: 'https://acme.example/pull/1', label: 'PR #1' })}
        onResolve={onResolve}
      />
    ))

    fireEvent.click(screen.getByTestId('untrusted-link-remember'))
    fireEvent.click(screen.getByTestId('untrusted-link-scope-wildcard'))
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({
      approved: true,
      trust: { kind: 'domains', patterns: ['acme.example', '*.acme.example'] },
    })
  })

  it('omits wildcard option for IP literals and omits domain options for unencrypted http links', () => {
    const onResolve = vi.fn()
    const ipView = render(() => (
      <UntrustedLinkDialog
        request={requestOf({ uri: 'https://192.168.1.10/ui', label: 'Dashboard' })}
        onResolve={onResolve}
      />
    ))
    fireEvent.click(screen.getByTestId('untrusted-link-remember'))
    expect(screen.getByTestId('untrusted-link-scope-exact')).toBeInTheDocument()
    expect(screen.queryByTestId('untrusted-link-scope-wildcard')).not.toBeInTheDocument()
    expect(screen.getByTestId('untrusted-link-scope-all')).toBeInTheDocument()
    ipView.unmount()

    render(() => (
      <UntrustedLinkDialog
        request={requestOf({ uri: 'http://acme.example/plain', label: 'Plain', insecure: true })}
        onResolve={onResolve}
      />
    ))
    fireEvent.click(screen.getByTestId('untrusted-link-remember'))
    expect(screen.queryByTestId('untrusted-link-scope-exact')).not.toBeInTheDocument()
    expect(screen.queryByTestId('untrusted-link-scope-wildcard')).not.toBeInTheDocument()
    expect(screen.getByTestId('untrusted-link-scope-all')).toBeChecked()

    // Still requires two clicks on the danger ConfirmButton.
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('untrusted-link-open'))
    expect(onResolve).toHaveBeenCalledWith({
      approved: true,
      trust: { kind: 'disable-all' },
    })
  })
})
