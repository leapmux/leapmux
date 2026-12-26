import type { LinkConfirmState } from './createLinkConfirm'
import { describe, expect, it, vi } from 'vitest'
import { createDialogState } from './createDialogState'
import { createLinkConfirm } from './createLinkConfirm'

describe('createLinkConfirm', () => {
  it('opens the prompt with the request, resolves what the user chose, and commits trust on approval', async () => {
    const dialog = createDialogState<LinkConfirmState>()
    const onTrust = vi.fn()
    const confirmLink = createLinkConfirm(dialog, onTrust)
    const request = {
      uri: 'https://evil.example/',
      label: 'https://good.example/',
      insecure: false,
      labelMismatch: true,
      misleadingLabel: 'https://good.example/',
    }

    const answer = confirmLink(request)
    expect(dialog.value()?.request).toEqual(request)

    dialog.value()?.resolve({ approved: true, trust: { kind: 'domains', patterns: ['evil.example'] } })
    await expect(answer).resolves.toBe(true)
    expect(onTrust).toHaveBeenCalledExactlyOnceWith({ kind: 'domains', patterns: ['evil.example'] })
  })

  it('does not invoke onTrust when cancelled or replaced by a newer click', async () => {
    const dialog = createDialogState<LinkConfirmState>()
    const onTrust = vi.fn()
    const confirmLink = createLinkConfirm(dialog, onTrust)
    const base = { insecure: false, labelMismatch: true, misleadingLabel: null }

    const cancelled = confirmLink({ uri: 'https://cancel.test/', label: 'cancel', ...base })
    dialog.value()?.resolve({ approved: false, trust: { kind: 'disable-all' } })
    await expect(cancelled).resolves.toBe(false)
    expect(onTrust).not.toHaveBeenCalled()

    // One slot holds one request, so the abandoned one must be ANSWERED. A
    // dropped resolver would park the first click's promise forever.
    const first = confirmLink({ uri: 'https://one.test/', label: 'one', ...base })
    const second = confirmLink({ uri: 'https://two.test/', label: 'two', ...base })

    await expect(first).resolves.toBe(false)
    expect(dialog.value()?.request.uri).toBe('https://two.test/')
    expect(onTrust).not.toHaveBeenCalled()

    dialog.value()?.resolve({ approved: true })
    await expect(second).resolves.toBe(true)
    expect(onTrust).not.toHaveBeenCalled()
  })
})
