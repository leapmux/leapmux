import type { SshAuthPromptEvent } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SshAuthDialog } from './SshAuthDialog'

function makePrompt(overrides: Partial<SshAuthPromptEvent> = {}): SshAuthPromptEvent {
  return {
    promptId: 'prompt-1',
    grantId: 'grant-1',
    hostLabel: 'prod-api',
    hopLabel: 'alice@10.0.0.42',
    kind: 'key_passphrase',
    promptText: '~/.ssh/id_ed25519',
    remoteNotice: '',
    keyPath: '~/.ssh/id_ed25519',
    keyFingerprint: 'SHA256:AbCdEf',
    defaultPersistence: 'session',
    allowSessionPersistence: true,
    allowKeyringPersistence: true,
    keyringLabel: 'macOS Keychain',
    inlineError: '',
    ...overrides,
  }
}

afterEach(() => {
  cleanup()
})

describe('SshAuthDialog', () => {
  it('renders key passphrase variant with session default, masked input, tooltip reveal toggle, and clears secret on submit', async () => {
    const onSubmit = vi.fn()
    const onCancel = vi.fn()
    render(() => (
      <SshAuthDialog
        prompt={makePrompt()}
        onSubmit={onSubmit}
        onCancel={onCancel}
      />
    ))

    expect(screen.getByText('Unlock SSH key')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-auth-context')).toHaveTextContent('prod-api (alice@10.0.0.42)')
    expect(screen.getByTestId('ssh-auth-context')).toHaveTextContent('~/.ssh/id_ed25519 (SHA256:AbCdEf)')

    const input = screen.getByTestId('ssh-auth-secret-input') as HTMLInputElement
    expect(input.type).toBe('password')
    expect(input.getAttribute('autocomplete')).toBe('off')

    // Reveal button uses Tooltip (no DOM title attribute).
    const revealBtn = screen.getByTestId('ssh-auth-secret-input-reveal')
    expect(revealBtn.getAttribute('title')).toBeNull()
    fireEvent.click(revealBtn)
    expect(input.type).toBe('text')
    fireEvent.click(revealBtn)
    expect(input.type).toBe('password')

    // Persistence defaults to "Until LeapMux quits" (session).
    const sessionRadio = screen.getByRole('radio', { name: 'Until LeapMux quits' })
    expect(sessionRadio).toHaveAttribute('aria-checked', 'true')
    const keyringRadio = screen.getByRole('radio', { name: 'macOS Keychain' })
    fireEvent.click(keyringRadio)
    expect(keyringRadio).toHaveAttribute('aria-checked', 'true')

    fireEvent.input(input, {
      target: { value: 'my-passphrase' },
    })
    fireEvent.click(screen.getByTestId('ssh-auth-submit'))

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledExactlyOnceWith('my-passphrase', 'os_keyring')
    })
    expect(input.value).toBe('')
  })

  it('renders server password and PAM keyboard-interactive variant with framed remote notice and Use once default', async () => {
    const onSubmit = vi.fn()
    render(() => (
      <SshAuthDialog
        prompt={makePrompt({
          kind: 'keyboard_interactive',
          promptText: 'Password: ',
          remoteNotice: 'Duo two-factor login for alice\nEnter a passcode.',
          keyPath: '',
          keyFingerprint: '',
          defaultPersistence: 'once',
          allowSessionPersistence: true,
          allowKeyringPersistence: true,
          inlineError: 'Previous saved password was rejected.',
        })}
        onSubmit={onSubmit}
        onCancel={vi.fn()}
      />
    ))

    expect(screen.getByText('Sign in to prod-api')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-auth-context')).toHaveTextContent('Verified hop:')
    expect(screen.getByTestId('ssh-auth-context')).toHaveTextContent('alice@10.0.0.42')
    expect(screen.getByTestId('ssh-auth-remote-notice')).toHaveTextContent('Message from remote server')
    expect(screen.getByTestId('ssh-auth-remote-notice')).toHaveTextContent('Duo two-factor login for alice')
    expect(screen.getByTestId('ssh-auth-inline-error')).toHaveTextContent('Previous saved password was rejected.')

    expect(screen.getByRole('radio', { name: 'Use once' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: 'This session' })).toBeInTheDocument()

    const input = screen.getByTestId('ssh-auth-secret-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'hunter2' },
    })
    fireEvent.click(screen.getByTestId('ssh-auth-submit'))
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledExactlyOnceWith('hunter2', 'once')
    })
  })

  it('renders security key touch variant with spinner and Cancel button only', () => {
    const onCancel = vi.fn()
    render(() => (
      <SshAuthDialog
        prompt={makePrompt({
          kind: 'security_key_touch',
          promptText: 'Confirm user presence for key ED25519-SK',
          allowSessionPersistence: false,
          allowKeyringPersistence: false,
          defaultPersistence: 'once',
        })}
        onSubmit={vi.fn()}
        onCancel={onCancel}
      />
    ))

    expect(screen.getByText('Security key required')).toBeInTheDocument()
    expect(screen.getByTestId('ssh-auth-touch-prompt')).toHaveTextContent('Confirm user presence for key ED25519-SK')
    expect(screen.getByTestId('ssh-auth-touch-prompt')).toHaveTextContent('Touch your security key to continue.')
    expect(screen.queryByTestId('ssh-auth-secret-input')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ssh-auth-persistence')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ssh-auth-submit')).not.toBeInTheDocument()

    fireEvent.click(screen.getByTestId('ssh-auth-cancel'))
    expect(onCancel).toHaveBeenCalledOnce()
  })

  it('renders hardware PIN variant with masked input, no persistence group, and once-only note', async () => {
    const onSubmit = vi.fn()
    render(() => (
      <SshAuthDialog
        prompt={makePrompt({
          kind: 'hardware_pin',
          promptText: 'Enter PIN for ED25519-SK key',
          allowSessionPersistence: false,
          allowKeyringPersistence: false,
          defaultPersistence: 'once',
        })}
        onSubmit={onSubmit}
        onCancel={vi.fn()}
      />
    ))

    expect(screen.getByText('Security key PIN required')).toBeInTheDocument()
    expect(screen.queryByTestId('ssh-auth-persistence')).not.toBeInTheDocument()
    expect(screen.getByTestId('ssh-auth-pin-note')).toHaveTextContent('PINs are used once and never saved.')

    const input = screen.getByTestId('ssh-auth-secret-input') as HTMLInputElement
    expect(input.type).toBe('password')
    fireEvent.input(input, {
      target: { value: '123456' },
    })
    fireEvent.click(screen.getByTestId('ssh-auth-submit'))
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledExactlyOnceWith('123456', 'once')
    })
  })
})
