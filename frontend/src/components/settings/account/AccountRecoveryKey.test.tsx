import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as blobDownload from '~/lib/blobDownload'
import { NO_CURRENT_KEY_REASON } from '~/lib/workspaceTitle'
import { provideAccountKeyring } from '~/stores/accountKeyring.store'
import { fakeKeyring } from '~/test-support/workspaceTitles'
import { AccountRecoveryKey } from './AccountRecoveryKey'

const OUTDATED = 'The Recovery Key that you saved no longer opens new titles.'

/** The app shell provides the store, and the settings render outside the shell. */
function renderRow(overrides: Partial<AccountKeyringStore> = {}) {
  const [mounted, setMounted] = createSignal(true)
  const Shell = () => {
    provideAccountKeyring(fakeKeyring(overrides))
    return null
  }
  render(() => (
    <>
      <Show when={mounted()}><Shell /></Show>
      <AccountRecoveryKey />
    </>
  ))
  return { setMounted }
}

const downloadButton = () => screen.getByRole('button', { name: 'Download Recovery Key' })

// `accountKeyring.store.test.ts` covers when the saved Recovery Key is out of date, also
// after a rotation that uses the number of the download again.
describe('AccountRecoveryKey', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('downloads the key as a text file, and shows the notice after a rotation', async () => {
    const save = vi.spyOn(blobDownload, 'triggerBlobDownload').mockImplementation(() => {})
    const [outdated, setOutdated] = createSignal(false)
    renderRow({ exportRecoveryKey: async () => 'LMXR1-KEY', recoveryKeyOutdated: outdated })
    expect(screen.queryByText(OUTDATED, { exact: false })).toBeNull()
    fireEvent.click(downloadButton())
    await waitFor(() => expect(save).toHaveBeenCalledOnce())
    const [blob, name] = save.mock.calls[0]!
    expect(await blob.text()).toBe('LMXR1-KEY\n')
    expect(name).toBe('leapmux-recovery-key.txt')
    expect(screen.queryByText(OUTDATED, { exact: false })).toBeNull()
    setOutdated(true)
    expect(screen.getByText(OUTDATED, { exact: false })).toBeInTheDocument()
  })

  it.each([
    ['older', NO_CURRENT_KEY_REASON],
    ['locked', NO_CURRENT_KEY_REASON],
    ['none', 'Your account gets its Recovery Key with its first workspace.'],
  ] as const)('keeps the download off in the state %s, and says why', async (access, reason) => {
    renderRow({ access: () => access })
    expect(downloadButton()).toBeDisabled()
    expect(screen.queryByText(OUTDATED, { exact: false })).toBeNull()
    fireEvent.pointerEnter(downloadButton().parentElement!)
    expect(await screen.findByText(reason)).toBeInTheDocument()
    // An import is how the device gets the key.
    expect(screen.getByRole('button', { name: 'Import Recovery Key…' })).toBeEnabled()
  })

  it('reports why a download failed, and saves no file', async () => {
    const save = vi.spyOn(blobDownload, 'triggerBlobDownload').mockImplementation(() => {})
    renderRow({
      exportRecoveryKey: async () => {
        throw new Error('The Hub is unavailable.')
      },
    })
    fireEvent.click(downloadButton())
    expect(await screen.findByText('The Hub is unavailable.', { exact: false })).toBeInTheDocument()
    expect(save).not.toHaveBeenCalled()
    expect(downloadButton()).toBeEnabled()
  })

  it('imports a key through the same dialog as the sidebar, and shows a wrong key as an error', async () => {
    renderRow({
      importRecoveryKey: async () => {
        throw new Error('The Recovery Key is not complete.')
      },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Import Recovery Key…' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.input(within(dialog).getByLabelText('Recovery Key'), { target: { value: 'wrong' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Import' }))
    await waitFor(() => expect(dialog).toHaveTextContent('The Recovery Key is not complete.'))
  })

  it('shows nothing after the app shell ends', () => {
    const { setMounted } = renderRow()
    expect(screen.getByTestId('account-recovery-key')).toBeInTheDocument()
    setMounted(false)
    expect(screen.queryByTestId('account-recovery-key')).toBeNull()
  })
})
