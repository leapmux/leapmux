import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CommandSnippet } from './CommandSnippet'

const { copyTextToClipboard } = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn(),
}))

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard,
}))

beforeEach(() => {
  copyTextToClipboard.mockReset()
})

afterEach(cleanup)

describe('CommandSnippet', () => {
  it('copies the command and shows Copied feedback on success', async () => {
    copyTextToClipboard.mockResolvedValue(true)
    render(() => <CommandSnippet command="leapmux setup" />)
    expect(screen.getByText('leapmux setup')).toBeVisible()
    const button = screen.getByRole('button', { name: 'Copy' })
    fireEvent.click(button)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copied' })).toBeVisible())
    expect(copyTextToClipboard).toHaveBeenCalledWith('leapmux setup')
  })

  it('keeps the custom copy label when clipboard write fails', async () => {
    copyTextToClipboard.mockResolvedValue(false)
    render(() => <CommandSnippet command="leapmux setup resolve-profile" copyLabel="Copy command" />)
    const button = screen.getByRole('button', { name: 'Copy command' })
    fireEvent.click(button)
    await waitFor(() => expect(copyTextToClipboard).toHaveBeenCalledWith('leapmux setup resolve-profile'))
    expect(screen.getByRole('button', { name: 'Copy command' })).toBeVisible()
  })
})
