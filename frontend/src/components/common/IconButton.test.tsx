import { render, screen } from '@solidjs/testing-library'
import { Globe } from 'lucide-solid'
import { describe, expect, it } from 'vitest'
import { spinner } from '~/styles/animations.css'
import { IconButton, IconButtonState } from './IconButton'

describe('IconButton', () => {
  it('uses title as the accessible name when aria-label is omitted', () => {
    render(() => <IconButton icon={Globe} title="New browser" />)

    const button = screen.getByRole('button', { name: 'New browser' })
    expect(button.getAttribute('aria-label')).toBe('New browser')
  })

  it('preserves an explicit aria-label when title carries different text', () => {
    render(() => (
      <IconButton
        icon={Globe}
        title="New browser (Ctrl+B)"
        aria-label="New browser"
      />
    ))

    const button = screen.getByRole('button', { name: 'New browser' })
    expect(button.getAttribute('aria-label')).toBe('New browser')
  })

  it('describes a disabled button with its title when aria-label differs', () => {
    render(() => (
      <IconButton
        icon={Globe}
        state={IconButtonState.Disabled}
        title="Chrome for Testing needs libnss3.so."
        aria-label="New browser"
      />
    ))

    const button = screen.getByRole('button', { name: 'New browser' })
    expect(button).toBeDisabled()
    const descId = button.getAttribute('aria-describedby')
    expect(descId).toBeTruthy()
    expect(document.getElementById(descId!)?.textContent).toBe('Chrome for Testing needs libnss3.so.')
  })

  it('keeps an explicit aria-label when title is omitted', () => {
    render(() => <IconButton icon={Globe} aria-label="Close" />)

    const button = screen.getByRole('button', { name: 'Close' })
    expect(button.getAttribute('aria-label')).toBe('Close')
  })

  it('disables the button and renders a spinner in loading state', () => {
    render(() => (
      <IconButton
        icon={Globe}
        state={IconButtonState.Loading}
        title="Starting..."
        aria-label="New browser"
      />
    ))

    const button = screen.getByRole('button', { name: 'New browser' })
    expect(button).toBeDisabled()
    const svg = button.querySelector('svg')
    expect(svg).not.toBeNull()
    expect(svg?.classList.contains(spinner)).toBe(true)
  })
})
