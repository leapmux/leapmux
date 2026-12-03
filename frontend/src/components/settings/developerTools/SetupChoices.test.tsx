import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { setupHost } from '~/test-support/developerTools'
import { SetupChoices } from './SetupChoices'

afterEach(cleanup)

describe('SetupChoices', () => {
  it('keeps the comparison open and restores the mixed checkbox and keyboard focus on Undo', () => {
    const hosts = [
      setupHost('mac'),
      setupHost('linux', true, true),
      setupHost('windows', false),
    ]
    const [values, setValues] = createSignal({})
    render(() => <SetupChoices hosts={hosts} overrides={values()} onChange={setValues} />)
    const profile = screen.getByRole<HTMLInputElement>('checkbox', { name: /Update Nushell startup file/ })
    const compare = screen.getByText('Compare current settings').parentElement as HTMLDetailsElement
    compare.open = true
    expect(profile.indeterminate).toBe(true)
    fireEvent.click(profile)
    expect(profile.indeterminate).toBe(false)
    expect(profile.checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(profile.indeterminate).toBe(true)
    expect(document.activeElement).toBe(profile)
    expect(compare.open).toBe(true)
  })
})
