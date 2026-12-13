import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { formatOptionsHint, LaunchOptionsDisclosure } from './LaunchOptionsDisclosure'

describe('formatOptionsHint', () => {
  it('capitalizes the first present item and ignores falsy entries', () => {
    expect(formatOptionsHint([])).toBe('')
    expect(formatOptionsHint([false, undefined, null])).toBe('')
    expect(formatOptionsHint([false, 'title', undefined, 'resume'])).toBe('Title, resume')
    expect(formatOptionsHint(['parent', 'title', 'startup', 'resume'])).toBe('Parent, title, startup, resume')
  })
})

describe('LaunchOptionsDisclosure', () => {
  it('shows the default hint when collapsed and hides the summary when expanded', () => {
    const [open, setOpen] = createSignal(false)
    render(() => (
      <LaunchOptionsDisclosure
        open={open()}
        onOpenChange={setOpen}
        hasError={false}
        overrides={[]}
        defaultHint="Parent, title, resume"
      >
        <div>Body</div>
      </LaunchOptionsDisclosure>
    ))

    expect(screen.getByText('Options', { exact: true })).toBeInTheDocument()
    expect(screen.getByTestId('launcher-options-summary')).toHaveTextContent('Parent, title, resume')

    setOpen(true)
    expect(screen.queryByTestId('launcher-options-summary')).toBeNull()
  })

  it('shows joined active overrides instead of the default hint when collapsed', () => {
    const [open, setOpen] = createSignal(false)
    render(() => (
      <LaunchOptionsDisclosure
        open={open()}
        onOpenChange={setOpen}
        hasError={false}
        overrides={['Child of Review', 'Resuming session']}
        defaultHint="Parent, title, resume"
      >
        <div>Body</div>
      </LaunchOptionsDisclosure>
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
      <LaunchOptionsDisclosure
        open={open()}
        onOpenChange={handleOpenChange}
        hasError={hasError()}
        overrides={['Title: Bad']}
        defaultHint="Title, resume"
      >
        <div>Body</div>
      </LaunchOptionsDisclosure>
    ))

    const details = screen.getByTestId('launcher-options') as HTMLDetailsElement
    expect(details.open).toBe(false)

    setHasError(true)
    expect(latestOpen).toBe(true)
    expect(details.open).toBe(true)

    // Manually collapsing while the error remains does not fight the user
    // and surfaces an error badge on the collapsed bar.
    details.open = false
    fireEvent(details, new Event('toggle'))
    expect(latestOpen).toBe(false)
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
      <LaunchOptionsDisclosure
        open={open()}
        onOpenChange={handleOpenChange}
        hasError
        overrides={[]}
        defaultHint="Title"
      >
        <div>Body</div>
      </LaunchOptionsDisclosure>
    ))

    expect(latestOpen).toBe(true)
    expect((screen.getByTestId('launcher-options') as HTMLDetailsElement).open).toBe(true)
  })
})
