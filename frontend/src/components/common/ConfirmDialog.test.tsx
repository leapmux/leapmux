import type { ComponentProps, Setter } from 'solid-js'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { motion } from '~/styles/tokens'
import { ConfirmDialog } from './ConfirmDialog'

// jsdom does not implement the native dialog methods.
// These spies keep the open attribute and close event consistent.
// Component mount and cleanup then match the browser behavior.
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  })
})

describe('ConfirmDialog', () => {
  it('renders with title and message', () => {
    render(() => (
      <ConfirmDialog
        title="Delete Item"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Are you sure?</p>
      </ConfirmDialog>
    ))
    expect(screen.getByText('Delete Item')).toBeInTheDocument()
    expect(screen.getByText('Are you sure?')).toBeInTheDocument()
  })

  it('shows default button labels', () => {
    render(() => (
      <ConfirmDialog
        title="Test"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    expect(screen.getByText('Cancel')).toBeInTheDocument()
    expect(screen.getByText('OK')).toBeInTheDocument()
  })

  it('shows custom button labels', () => {
    render(() => (
      <ConfirmDialog
        title="Test"
        confirmLabel="Delete"
        cancelLabel="Keep"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    expect(screen.getByText('Keep')).toBeInTheDocument()
    expect(screen.getByText('Delete')).toBeInTheDocument()
  })

  it('calls onConfirm when confirm button is clicked', () => {
    const onConfirm = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        onConfirm={onConfirm}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    fireEvent.click(screen.getByText('OK'))
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  it('calls onCancel when cancel button is clicked', () => {
    const onCancel = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        onConfirm={() => {}}
        onCancel={onCancel}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    fireEvent.click(screen.getByText('Cancel'))
    expect(onCancel).toHaveBeenCalledOnce()
  })

  it('uses ConfirmButton in danger mode', () => {
    const onConfirm = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        confirmLabel="Delete"
        danger
        onConfirm={onConfirm}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    // ConfirmButton requires two clicks in danger mode.
    const deleteBtn = screen.getByRole('button', { name: 'Delete' })
    expect(screen.queryByRole('button', { name: 'Confirm?' })).not.toBeInTheDocument()
    // The first click arms the button without confirming.
    fireEvent.click(deleteBtn)
    expect(onConfirm).not.toHaveBeenCalled()
    expect(deleteBtn).toHaveAccessibleName('Confirm?')
    fireEvent.click(screen.getByRole('button', { name: 'Confirm?' }))
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  it('calls showModal on mount', () => {
    render(() => (
      <ConfirmDialog
        title="Test"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    expect(HTMLDialogElement.prototype.showModal).toHaveBeenCalled()
  })

  it('forwards data-testid to the dialog and confirm/cancel test-ids to their buttons', () => {
    render(() => (
      <ConfirmDialog
        title="Test"
        data-testid="my-dialog"
        cancelTestId="my-cancel"
        confirmTestId="my-confirm"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    expect(screen.getByTestId('my-dialog')).toBeInTheDocument()
    expect(screen.getByTestId('my-cancel')).toBeInTheDocument()
    expect(screen.getByTestId('my-confirm')).toBeInTheDocument()
  })

  it('submits the primary action through Enter outside danger mode', () => {
    const onConfirm = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        confirmTestId="my-confirm"
        data-testid="my-dialog"
        onConfirm={onConfirm}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    const form = screen.getByTestId('my-dialog').querySelector('form')!
    fireEvent.submit(form)
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  it('does not confirm a danger action through form submission', () => {
    const onConfirm = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        confirmLabel="Delete"
        confirmTestId="my-confirm"
        data-testid="my-dialog"
        danger
        onConfirm={onConfirm}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    const form = screen.getByTestId('my-dialog').querySelector('form')!
    fireEvent.submit(form)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('blocks form submission while busy', () => {
    const onConfirm = vi.fn()
    render(() => (
      <ConfirmDialog
        title="Test"
        data-testid="my-dialog"
        busy
        onConfirm={onConfirm}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    const form = screen.getByTestId('my-dialog').querySelector('form')!
    fireEvent.submit(form)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('disables cancel and confirm buttons when busy', () => {
    render(() => (
      <ConfirmDialog title="Test" busy onConfirm={() => {}} onCancel={() => {}}>
        <p>Are you sure?</p>
      </ConfirmDialog>
    ))

    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'OK' })).toBeDisabled()
  })

  it('enables cancel and confirm buttons when not busy', () => {
    render(() => (
      <ConfirmDialog title="Test" onConfirm={() => {}} onCancel={() => {}}>
        <p>Are you sure?</p>
      </ConfirmDialog>
    ))

    expect(screen.getByRole('button', { name: 'Cancel' })).not.toBeDisabled()
    expect(screen.getByRole('button', { name: 'OK' })).not.toBeDisabled()
  })

  it('renders only the cancel and the primary action', () => {
    render(() => (
      <ConfirmDialog
        title="Test"
        data-testid="solo-dialog"
        onConfirm={() => {}}
        onCancel={() => {}}
      >
        <p>Message</p>
      </ConfirmDialog>
    ))
    const footer = screen.getByTestId('solo-dialog').querySelector('footer')!
    const labels = [
      ...footer.querySelectorAll('button'),
    ].map(b => b.textContent?.trim())
    expect(labels).toEqual(['Cancel', 'OK'])
  })

  // A caller sets `busy` while the request of an action runs. The action that
  // the user pressed then shows a spinner, so a button that is only greyed
  // out does not look like a dialog that stopped responding.
  describe('busy spinner', () => {
    const spinnerIn = (testId: string) => within(screen.getByTestId(testId)).queryByTestId('confirm-dialog-spinner')

    /**
     * Render a dialog whose `busy` follows a signal that starts false. The
     * props that `props` returns go on top of the defaults: the title, the
     * test ids `dialog`, `primary` and `cancel`, and handlers that do nothing.
     * `props` receives the setter of the signal, so that a handler can start
     * a request. Returns the same setter.
     */
    function renderBusyDialog(
      props: (setBusy: Setter<boolean>) => Partial<Omit<ComponentProps<typeof ConfirmDialog>, 'busy' | 'children'>>,
    ): Setter<boolean> {
      const [busy, setBusy] = createSignal(false)
      const given = props(setBusy)
      render(() => (
        <ConfirmDialog
          title="Test"
          data-testid="dialog"
          confirmTestId="primary"
          cancelTestId="cancel"
          onConfirm={() => {}}
          onCancel={() => {}}
          {...given}
          busy={busy()}
        >
          <p>Message</p>
        </ConfirmDialog>
      ))
      return setBusy
    }

    it('shows no spinner while the dialog is not busy', () => {
      render(() => (
        <ConfirmDialog title="Test" confirmTestId="primary" onConfirm={() => {}} onCancel={() => {}}>
          <p>Message</p>
        </ConfirmDialog>
      ))

      fireEvent.click(screen.getByTestId('primary'))

      expect(screen.queryByTestId('confirm-dialog-spinner')).not.toBeInTheDocument()
    })

    it('shows a spinner in the primary action while its request runs', () => {
      const setBusy = renderBusyDialog(setBusy => ({
        confirmLabel: 'Save',
        onConfirm: () => setBusy(true),
      }))

      fireEvent.click(screen.getByTestId('primary'))

      expect(spinnerIn('primary')).toBeInTheDocument()
      expect(spinnerIn('cancel')).not.toBeInTheDocument()
      // The label stays, so the button keeps its name while the request runs.
      expect(screen.getByTestId('primary')).toHaveTextContent('Save')

      setBusy(false)
      expect(screen.queryByTestId('confirm-dialog-spinner')).not.toBeInTheDocument()
    })

    it('shows a spinner in a danger primary action after the confirming click', () => {
      renderBusyDialog(setBusy => ({
        confirmLabel: 'Stop',
        danger: true,
        onConfirm: () => setBusy(true),
      }))

      fireEvent.click(screen.getByTestId('primary'))
      // The first click only arms the button, so no request runs yet.
      expect(screen.queryByTestId('confirm-dialog-spinner')).not.toBeInTheDocument()
      fireEvent.click(screen.getByTestId('primary'))

      expect(spinnerIn('primary')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled()
    })

    it('moves the spinner to the action that the user pressed last', () => {
      const setBusy = renderBusyDialog(setBusy => ({
        onConfirm: () => setBusy(true),
        onCancel: () => setBusy(true),
      }))

      fireEvent.click(screen.getByTestId('cancel'))
      expect(spinnerIn('cancel')).toBeInTheDocument()
      // The request of the cancel action failed, and the user then takes
      // the primary one.
      setBusy(false)
      fireEvent.click(screen.getByTestId('primary'))

      expect(spinnerIn('primary')).toBeInTheDocument()
      expect(spinnerIn('cancel')).not.toBeInTheDocument()
    })

    // Enter submits the form, which is a press of the primary action as well.
    it('moves the spinner to the primary action that Enter submits', () => {
      const setBusy = renderBusyDialog(setBusy => ({
        onConfirm: () => setBusy(true),
        onCancel: () => setBusy(true),
      }))

      fireEvent.click(screen.getByTestId('cancel'))
      expect(spinnerIn('cancel')).toBeInTheDocument()
      setBusy(false)
      fireEvent.submit(screen.getByTestId('primary').closest('form')!)

      expect(spinnerIn('primary')).toBeInTheDocument()
      expect(spinnerIn('cancel')).not.toBeInTheDocument()
    })

    // A caller's onCancel can start a request too, as the agent startup
    // prompt does for its decline. The spinner must then turn in Cancel, and
    // never in the primary action that the user did not press.
    it('shows the spinner in the cancel action when its request runs', () => {
      renderBusyDialog(setBusy => ({
        onCancel: () => {
          setBusy(true)
        },
      }))

      fireEvent.click(screen.getByTestId('cancel'))

      expect(spinnerIn('cancel')).toBeInTheDocument()
      expect(spinnerIn('primary')).not.toBeInTheDocument()
      expect(screen.getByTestId('cancel')).toHaveTextContent('Cancel')
    })

    // Escape, the close button and a backdrop click reach onCancel through
    // the dialog's own close path. They count as a press of Cancel.
    it('shows the spinner in the cancel action after a dismiss starts a request', () => {
      vi.useFakeTimers()
      try {
        renderBusyDialog(setBusy => ({
          onCancel: () => {
            setBusy(true)
            return new Promise<boolean>(() => {})
          },
        }))

        fireEvent(screen.getByTestId('dialog'), new Event('cancel', { cancelable: true }))
        vi.advanceTimersByTime(motion.fast)

        expect(spinnerIn('cancel')).toBeInTheDocument()
        expect(spinnerIn('primary')).not.toBeInTheDocument()
      }
      finally {
        vi.useRealTimers()
      }
    })

    // No press precedes the busy state here, as in a dialog that a caller
    // opens while its request already runs.
    it('shows the spinner in the primary action of a dialog that opens busy', () => {
      render(() => (
        <ConfirmDialog
          title="Test"
          confirmTestId="primary"
          cancelTestId="cancel"
          busy
          onConfirm={() => {}}
          onCancel={() => {}}
        >
          <p>Message</p>
        </ConfirmDialog>
      ))

      expect(spinnerIn('primary')).toBeInTheDocument()
      expect(spinnerIn('cancel')).not.toBeInTheDocument()
    })
  })

  it.each([false, true])('turns only the primary action off with confirmDisabled, with danger %s', (danger) => {
    const onConfirm = vi.fn()
    const onCancel = vi.fn()
    render(() => (
      <ConfirmDialog title="Test" danger={danger} confirmDisabled confirmLabel="Remove" confirmTestId="confirm" onConfirm={onConfirm} onCancel={onCancel}>
        <p>Message</p>
      </ConfirmDialog>
    ))
    expect(screen.getByTestId('confirm')).toBeDisabled()
    fireEvent.submit(screen.getByTestId('confirm').closest('form')!)
    expect(onConfirm).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('Cancel'))
    expect(onCancel).toHaveBeenCalledOnce()
  })
})
