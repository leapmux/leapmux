/// <reference types="vitest/globals" />
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { showInfoToast } from '~/components/common/Toast'
import { copyTextToClipboard } from '~/lib/clipboard'
import { settle } from '~/test-support/async'
import { showDeletionToast } from './deletionToast'

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
}))
vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn(),
}))

const COMMIT = '4f0c2a7b9d1e6f3a5c8b0d2e4f6a8c1b3d5e7f90'

describe('showDeletionToast', () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  it.each([
    undefined,
    { holder: 'branch', id: '' } as const,
  ])('shows the message alone without a commit (%j)', (deleted) => {
    showDeletionToast('Branch deleted', deleted)
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Branch deleted')
  })

  it.each([
    {
      message: 'Branch deleted',
      holder: 'branch',
      text: `Branch deleted. The branch pointed at commit ${COMMIT}.`,
    },
    {
      message: 'Deleted worktree /wt.',
      holder: 'detached HEAD',
      text: `Deleted worktree /wt. The detached HEAD pointed at commit ${COMMIT}.`,
    },
  ] as const)('states the full commit of the $holder and offers to copy it', async ({ message, holder, text }) => {
    vi.mocked(copyTextToClipboard).mockResolvedValue(true)
    showDeletionToast(message, { holder, id: COMMIT })
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith(text, {
      label: 'Copy Commit ID',
      run: expect.any(Function),
    })

    vi.mocked(showInfoToast).mock.calls[0]![1]!.run()
    expect(copyTextToClipboard).toHaveBeenCalledExactlyOnceWith(COMMIT)
    await settle()
    expect(showInfoToast).toHaveBeenCalledOnce()
  })

  // The click dismisses the toast, and no other place shows the commit again.
  it('shows the commit again when the clipboard refuses it', async () => {
    vi.mocked(copyTextToClipboard).mockResolvedValue(false)
    showDeletionToast('Branch deleted', { holder: 'branch', id: COMMIT })
    vi.mocked(showInfoToast).mock.calls[0]![1]!.run()
    await settle()
    expect(showInfoToast).toHaveBeenCalledTimes(2)
    expect(vi.mocked(showInfoToast).mock.calls[1]![0]).toContain(COMMIT)
  })
})
