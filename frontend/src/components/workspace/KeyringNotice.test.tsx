import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as toast from '~/components/common/Toast'
import { deferred } from '~/test-support/async'
import { fakeKeyring } from '~/test-support/workspaceTitles'
import { KeyringNotice } from './KeyringNotice'

type Access = ReturnType<AccountKeyringStore['access']>

/** A store without the current key, whose state the test changes. */
function lockedKeyring(overrides: Partial<AccountKeyringStore> = {}) {
  const [access, setAccess] = createSignal<Access>('locked')
  const keyring = fakeKeyring({
    access,
    canSeal: () => access() !== 'locked' && access() !== 'older',
    ...overrides,
  })
  render(() => <KeyringNotice keyring={keyring} />)
  return { setAccess }
}

function openDialog(button: string) {
  fireEvent.click(screen.getByRole('button', { name: button }))
  return screen.findByRole('dialog')
}

describe('KeyringNotice', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each<Access>(['unknown', 'none', 'current'])('shows nothing in the state %s', (state) => {
    const { setAccess } = lockedKeyring()
    setAccess(state)
    expect(screen.queryByTestId('keyring-notice')).toBeNull()
  })

  it('says that the device cannot read the titles, or that its key is older', () => {
    const { setAccess } = lockedKeyring()
    expect(screen.getByRole('status')).toHaveTextContent('This device cannot read the titles of your workspaces yet. Start one of your Workers, or import your Recovery Key.')
    setAccess('older')
    expect(screen.getByRole('status')).toHaveTextContent('This device has an older key, so it cannot create or rename workspaces. Start one of your Workers, or import your current Recovery Key.')
  })

  it('offers both ways as small buttons, which share a row of the sidebar', () => {
    lockedKeyring()
    const buttons = within(screen.getByTestId('keyring-notice')).getAllByRole('button')
    expect(buttons.map(button => button.textContent)).toEqual(['Start Over…', 'Import Recovery Key…'])
    for (const button of buttons)
      expect(button).toHaveClass('small')
    expect(buttons[0]).toHaveClass('outline')
    expect(buttons[1], 'the main action is the last one').not.toHaveClass('outline')
  })

  describe('Import Recovery Key', () => {
    it.each([
      [false, 'This device can read the titles of your workspaces now.'],
      [true, 'This Recovery Key is older than your current key. It opens only the titles from before the key changed.'],
    ])('imports the pasted key and says what it opens (older: %s)', async (older, message) => {
      const info = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
      const importRecoveryKey = vi.fn(async () => ({ older }))
      lockedKeyring({ importRecoveryKey })
      const dialog = await openDialog('Import Recovery Key…')
      fireEvent.input(within(dialog).getByLabelText('Recovery Key'), { target: { value: 'LMXR1-ABC' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Import' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      expect(importRecoveryKey).toHaveBeenCalledExactlyOnceWith('LMXR1-ABC')
      expect(info).toHaveBeenCalledExactlyOnceWith(message)
    })

    it('stays open with the reason and the text when the key is wrong', async () => {
      const importRecoveryKey = vi.fn(async () => {
        throw new Error('The Recovery Key is not complete.')
      })
      lockedKeyring({ importRecoveryKey })
      const dialog = await openDialog('Import Recovery Key…')
      const input = within(dialog).getByLabelText('Recovery Key')
      fireEvent.input(input, { target: { value: 'LMXR1-WRONG' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Import' }))
      await waitFor(() => expect(dialog).toHaveTextContent('The Recovery Key is not complete.'))
      expect(input).toHaveValue('LMXR1-WRONG')
      // A correction removes the old reason.
      fireEvent.input(input, { target: { value: 'LMXR1-RIGHT' } })
      expect(dialog).not.toHaveTextContent('The Recovery Key is not complete.')
    })

    it('asks for a key when the box is empty', async () => {
      const importRecoveryKey = vi.fn()
      lockedKeyring({ importRecoveryKey })
      const dialog = await openDialog('Import Recovery Key…')
      fireEvent.input(within(dialog).getByLabelText('Recovery Key'), { target: { value: '  \n' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Import' }))
      expect(dialog).toHaveTextContent('Paste your Recovery Key first.')
      expect(importRecoveryKey).not.toHaveBeenCalled()
    })
  })

  describe('Start Over', () => {
    async function confirm(dialog: HTMLElement) {
      fireEvent.click(within(dialog).getByRole('button', { name: 'Start Over' }))
      fireEvent.click(await within(dialog).findByRole('button', { name: 'Confirm?' }))
    }

    it('creates the key only after the confirmation', async () => {
      const done = deferred<void>()
      const startOver = vi.fn(() => done.promise)
      const { setAccess } = lockedKeyring({ startOver })
      const dialog = await openDialog('Start Over…')
      expect(dialog).toHaveTextContent('You cannot read the titles of your existing workspaces, unless a Worker that still has the old key connects again.')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Start Over' }))
      expect(startOver).not.toHaveBeenCalled()
      fireEvent.click(await within(dialog).findByRole('button', { name: 'Confirm?' }))
      expect(startOver).toHaveBeenCalledOnce()
      expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled()
      // The notice disappears before the dialog closes.
      setAccess('current')
      expect(screen.queryByTestId('keyring-notice')).toBeNull()
      expect(dialog).toBeInTheDocument()
      done.resolve()
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    })

    it('does nothing after Cancel', async () => {
      const startOver = vi.fn()
      lockedKeyring({ startOver })
      const dialog = await openDialog('Start Over…')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      expect(startOver).not.toHaveBeenCalled()
      expect(screen.getByTestId('keyring-notice')).toBeInTheDocument()
    })

    it('stays open with the reason when the Hub refuses', async () => {
      lockedKeyring({
        startOver: async () => {
          throw new Error('The Hub did not confirm the new key.')
        },
      })
      const dialog = await openDialog('Start Over…')
      await confirm(dialog)
      await waitFor(() => expect(dialog).toHaveTextContent('The Hub did not confirm the new key.'))
    })
  })
})
