import { render, screen } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { Kbd } from './Kbd'
import * as styles from './Kbd.css'

describe('Kbd', () => {
  it('draws the shortcut as a keyboard element with the shared look', () => {
    render(() => <Kbd>Ctrl+Shift+P</Kbd>)
    const key = screen.getByText('Ctrl+Shift+P')
    expect(key.tagName).toBe('KBD')
    expect(key).toHaveClass(styles.kbd)
  })
})
