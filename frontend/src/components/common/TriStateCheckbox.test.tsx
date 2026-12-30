import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TriStateCheckbox } from './TriStateCheckbox'

describe('TriStateCheckbox', () => {
  it('shows the state of its rows, and asks for the opposite of "all"', () => {
    const [state, setState] = createSignal<'all' | 'some' | 'none'>('some')
    const onChange = vi.fn()
    render(() => <TriStateCheckbox aria-label="Rows" state={state()} onChange={onChange} />)
    const box = screen.getByRole<HTMLInputElement>('checkbox', { name: 'Rows' })
    expect([box.checked, box.indeterminate]).toEqual([false, true])
    fireEvent.click(box)
    expect(onChange).toHaveBeenLastCalledWith(true)
    // Nothing changed yet, so the box still shows what the rows are.
    expect([box.checked, box.indeterminate]).toEqual([false, true])
    setState('all')
    expect([box.checked, box.indeterminate]).toEqual([true, false])
    fireEvent.click(box)
    expect(onChange).toHaveBeenLastCalledWith(false)
    setState('none')
    expect([box.checked, box.indeterminate]).toEqual([false, false])
    fireEvent.click(box)
    expect(onChange).toHaveBeenLastCalledWith(true)
  })
})
