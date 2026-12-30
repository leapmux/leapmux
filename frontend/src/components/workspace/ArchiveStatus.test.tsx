import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { ArchiveStatus } from './ArchiveStatus'

function setup(open = false) {
  const [visible, setVisible] = createSignal(open)
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal<string>()
  const load = vi.fn(async () => {})
  render(() => <ArchiveStatus archive={{ load, loading, error }} visible={visible} />)
  return { setVisible, setLoading, setError, load }
}

describe('ArchiveStatus', () => {
  it('loads the archive when the user opens the section', () => {
    const h = setup()
    expect(h.load).not.toHaveBeenCalled()
    h.setVisible(true)
    expect(h.load).toHaveBeenCalledOnce()
  })

  it('loads at once when the section is open already', () => {
    expect(setup(true).load).toHaveBeenCalledOnce()
  })

  it('shows the progress, and a failure that only the user retries', () => {
    const h = setup(true)
    h.setLoading(true)
    expect(screen.getByRole('status')).toHaveTextContent('Loading archived workspaces')
    h.setLoading(false)
    h.setError('The Hub is unavailable.')
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByRole('alert')).toHaveTextContent('The Hub is unavailable.')
    h.setVisible(false)
    h.setVisible(true)
    expect(h.load).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(h.load).toHaveBeenCalledTimes(2)
  })
})
