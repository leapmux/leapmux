import type { SshAuthPromptClosedEvent, SshAuthPromptEvent } from '~/api/platformBridge'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Dialog } from '~/components/common/Dialog'
import { motion } from '~/styles/tokens'
import { flush } from '~/test-support/async'
import { SshAuthDialogHost } from './SshAuthDialogHost'

const mocks = vi.hoisted(() => ({
  onSshAuthPrompt: vi.fn<(cb: (evt: SshAuthPromptEvent) => void) => Promise<() => void>>(),
  onSshAuthPromptClosed: vi.fn<(cb: (evt: SshAuthPromptClosedEvent) => void) => Promise<() => void>>(),
  respondSshAuthPrompt: vi.fn(),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    platformBridge: {
      ...actual.platformBridge,
      onSshAuthPrompt: mocks.onSshAuthPrompt,
      onSshAuthPromptClosed: mocks.onSshAuthPromptClosed,
      respondSshAuthPrompt: mocks.respondSshAuthPrompt,
    },
  }
})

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

let promptHandler: ((evt: SshAuthPromptEvent) => void) | null = null
let closedHandler: ((evt: SshAuthPromptClosedEvent) => void) | null = null
let unlistenPrompt: ReturnType<typeof vi.fn<() => void>>
let unlistenClosed: ReturnType<typeof vi.fn<() => void>>

beforeEach(() => {
  vi.clearAllMocks()
  promptHandler = null
  closedHandler = null
  unlistenPrompt = vi.fn()
  unlistenClosed = vi.fn()
  mocks.onSshAuthPrompt.mockImplementation(async (cb) => {
    promptHandler = cb
    return unlistenPrompt
  })
  mocks.onSshAuthPromptClosed.mockImplementation(async (cb) => {
    closedHandler = cb
    return unlistenClosed
  })
  mocks.respondSshAuthPrompt.mockResolvedValue(undefined)
})

afterEach(() => {
  cleanup()
})

describe('SshAuthDialogHost', () => {
  it('queues prompts FIFO, covers underlying dialogs, and dismisses security_key_touch immediately on prompt-closed', async () => {
    render(() => (
      <>
        <Dialog title="Underlying SSH Host Dialog" onClose={() => {}}>
          <button type="button" data-testid="underlying-btn">Save</button>
        </Dialog>
        <SshAuthDialogHost />
      </>
    ))
    await flush()

    // Emit SECURITY_KEY_TOUCH followed by a queued OTP prompt.
    promptHandler?.(makePrompt({
      promptId: 'p-touch',
      kind: 'security_key_touch',
      promptText: 'Confirm user presence for ED25519-SK',
      allowSessionPersistence: false,
      allowKeyringPersistence: false,
      defaultPersistence: 'once',
    }))
    promptHandler?.(makePrompt({
      promptId: 'p-otp',
      kind: 'keyboard_interactive',
      promptText: 'Verification code: ',
      allowSessionPersistence: false,
      allowKeyringPersistence: false,
      defaultPersistence: 'once',
    }))

    expect(screen.getByText('Security key required')).toBeInTheDocument()
    // Underlying dialog is marked inert while SshAuthDialog itself remains interactive.
    const underlyingDialog = screen.getByTestId('underlying-btn').closest('dialog')
    expect(underlyingDialog).toHaveAttribute('inert')
    expect(screen.getByTestId('ssh-auth-dialog')).not.toHaveAttribute('inert')

    // Dismissing p-touch via ssh-auth:prompt-closed immediately advances to p-otp with no FIFO deadlock.
    closedHandler?.({ promptId: 'p-touch', reason: 'completed' })
    expect(await screen.findByText('Sign in to prod-api')).toBeInTheDocument()
    expect(screen.getByText('Remote server prompt: Verification code:')).toBeInTheDocument()
    expect(underlyingDialog).toHaveAttribute('inert')
    expect(screen.getByTestId('ssh-auth-dialog')).not.toHaveAttribute('inert')

    fireEvent.input(screen.getByTestId('ssh-auth-secret-input'), {
      target: { value: '123456' },
    })
    fireEvent.click(screen.getByTestId('ssh-auth-submit'))
    await waitFor(() => {
      expect(mocks.respondSshAuthPrompt).toHaveBeenCalledExactlyOnceWith({
        promptId: 'p-otp',
        cancelled: false,
        secret: '123456',
        persistence: 'once',
      })
    })
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-auth-dialog')).not.toBeInTheDocument()
    })
    expect(underlyingDialog).not.toHaveAttribute('inert')
  })

  it('sends cancelled response on Escape and cancels active prompts on pagehide', async () => {
    vi.useFakeTimers()
    try {
      render(() => <SshAuthDialogHost />)
      await flush()

      promptHandler?.(makePrompt({ promptId: 'p-escape', inlineError: 'Wrong passphrase' }))
      expect(screen.getByTestId('ssh-auth-inline-error')).toHaveTextContent('Wrong passphrase')

      // Trigger native dialog cancel (Escape).
      const dialogEl = screen.getByTestId('ssh-auth-dialog')
      fireEvent(dialogEl, new Event('cancel', { cancelable: true }))
      vi.advanceTimersByTime(motion.fast + 10)
      await flush()

      expect(mocks.respondSshAuthPrompt).toHaveBeenCalledExactlyOnceWith({
        promptId: 'p-escape',
        cancelled: true,
      })

      // Active prompt during pagehide is cancelled and listeners are unsubscribed.
      mocks.respondSshAuthPrompt.mockClear()
      promptHandler?.(makePrompt({ promptId: 'p-pagehide' }))
      expect(screen.getByTestId('ssh-auth-dialog')).toBeInTheDocument()

      window.dispatchEvent(new Event('pagehide'))
      expect(mocks.respondSshAuthPrompt).toHaveBeenCalledExactlyOnceWith({
        promptId: 'p-pagehide',
        cancelled: true,
      })
      expect(unlistenPrompt).toHaveBeenCalledOnce()
      expect(unlistenClosed).toHaveBeenCalledOnce()
    }
    finally {
      vi.useRealTimers()
    }
  })
})
