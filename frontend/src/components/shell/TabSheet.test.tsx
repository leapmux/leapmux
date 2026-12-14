import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { expect, it } from 'vitest'
import { TabSheet } from './TabSheet'

it('traps keyboard focus across real and draft tabs and restores the invoking control', async () => {
  const [open, set] = createSignal(false)
  render(() => (
    <>
      <button type="button" onClick={() => set(true)}>Tabs</button>
      <TabSheet tileId="tile" open={open} onClose={() => set(false)} tabCount={() => 3}>
        <button type="button" role="tab" tabIndex={-1}>A</button>
        <button type="button" role="tab" aria-selected="true">New tab</button>
        <button type="button" role="tab" tabIndex={-1}>B</button>
        <button type="button">Close</button>
      </TabSheet>
    </>
  ))
  const trigger = screen.getByText('Tabs')
  trigger.focus()
  fireEvent.click(trigger)
  const draft = screen.getByText('New tab')
  expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent('3 Tabs')
  await waitFor(() => expect(draft).toHaveFocus())
  fireEvent.keyDown(draft, { key: 'Tab', shiftKey: true })
  expect(screen.getByText('Close')).toHaveFocus()
  fireEvent.keyDown(screen.getByText('Close'), { key: 'Tab' })
  expect(draft).toHaveFocus()
  fireEvent.keyDown(draft, { key: 'Escape' })
  expect(trigger).toHaveFocus()
})
