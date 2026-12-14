import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { formatOptionsHint, LaunchOptionsPanel, LaunchOptionsToggle } from './LaunchOptionsDisclosure'

describe('formatOptionsHint', () => {
  it('capitalizes the first present item and ignores falsy entries', () => {
    expect(formatOptionsHint([])).toBe('')
    expect(formatOptionsHint([false, undefined, null])).toBe('')
    expect(formatOptionsHint([false, 'title', undefined, 'resume'])).toBe('Title, resume')
    expect(formatOptionsHint(['parent', 'title', 'startup', 'resume'])).toBe('Parent, title, startup, resume')
  })
})

describe('LaunchOptionsToggle', () => {
  it('shows the default hint when collapsed and hides the summary when expanded', () => {
    const [open, setOpen] = createSignal(false)
    render(() => (
      <>
        <LaunchOptionsToggle
          open={open()}
          onOpenChange={setOpen}
          hasError={false}
          overrides={[]}
          defaultHint="Parent, title, resume"
          controlsId="opts-1"
        />
        <LaunchOptionsPanel open={open()} id="opts-1">
          <div>Body</div>
        </LaunchOptionsPanel>
      </>
    ))

    expect(screen.getByText('Options', { exact: true })).toBeInTheDocument()
    expect(screen.getByTestId('launcher-options')).toHaveAttribute('aria-controls', 'opts-1')
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Parent, title, resume')

    setOpen(true)
    expect(screen.queryByTestId('launcher-options-summary')).toBeNull()
  })

  it('shows joined active overrides instead of the default hint when collapsed', () => {
    const [open, setOpen] = createSignal(false)
    render(() => (
      <>
        <LaunchOptionsToggle
          open={open()}
          onOpenChange={setOpen}
          hasError={false}
          overrides={['Child of Review', 'Resuming session']}
          defaultHint="Parent, title, resume"
        />
        <LaunchOptionsPanel open={open()}>
          <div>Body</div>
        </LaunchOptionsPanel>
      </>
    ))

    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Child of Review · Resuming session')
  })

  it('auto-expands when an error appears and shows Needs attention if manually collapsed while invalid', () => {
    let latestOpen = false
    const [open, setOpen] = createSignal(false)
    const [hasError, setHasError] = createSignal(false)
    const handleOpenChange = (next: boolean) => {
      latestOpen = next
      setOpen(next)
    }
    render(() => (
      <>
        <LaunchOptionsToggle
          open={open()}
          onOpenChange={handleOpenChange}
          hasError={hasError()}
          overrides={['Title: Bad']}
          defaultHint="Title, resume"
        />
        <LaunchOptionsPanel open={open()}>
          <div>Body</div>
        </LaunchOptionsPanel>
      </>
    ))

    const trigger = screen.getByTestId('launcher-options')
    const panel = screen.getByTestId('launcher-options-panel')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(panel).toHaveAttribute('hidden')

    setHasError(true)
    expect(latestOpen).toBe(true)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(panel).not.toHaveAttribute('hidden')

    // Manually collapsing while the error remains does not fight the user
    // and surfaces an error badge on the collapsed chip.
    fireEvent.click(trigger)
    expect(latestOpen).toBe(false)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(trigger).toHaveAttribute('data-error', 'true')
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Needs attention')
  })

  it('auto-expands on initial mount when an error is already present', () => {
    let latestOpen = false
    const [open, setOpen] = createSignal(false)
    const handleOpenChange = (next: boolean) => {
      latestOpen = next
      setOpen(next)
    }
    render(() => (
      <>
        <LaunchOptionsToggle
          open={open()}
          onOpenChange={handleOpenChange}
          hasError
          overrides={[]}
          defaultHint="Title"
        />
        <LaunchOptionsPanel open={open()}>
          <div>Body</div>
        </LaunchOptionsPanel>
      </>
    ))

    expect(latestOpen).toBe(true)
    expect(screen.getByTestId('launcher-options')).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByTestId('launcher-options-panel')).not.toHaveAttribute('hidden')
  })
})
