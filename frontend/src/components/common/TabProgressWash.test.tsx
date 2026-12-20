import type { TabProgressView } from '~/stores/tab.helpers'
import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabProgressWash } from './TabProgressWash'
import * as styles from './TabProgressWash.css'

describe('TabProgressWash', () => {
  it('fills to the percent in the reported tone and states ARIA attributes', () => {
    render(() => (
      <TabProgressWash
        progress={{
          percent: 42,
          indeterminate: false,
          tone: 'warning',
          label: 'Migrating rows',
          valueText: '42%',
        }}
      />
    ))

    const bar = screen.getByRole('progressbar', { name: 'Migrating rows' })
    expect(bar).toHaveAttribute('data-testid', 'tab-progress')
    expect(bar).toHaveAttribute('data-tone', 'warning')
    expect(bar).not.toHaveAttribute('data-indeterminate')
    expect(bar).toHaveAttribute('aria-valuenow', '42')
    expect(bar).toHaveAttribute('aria-valuemin', '0')
    expect(bar).toHaveAttribute('aria-valuemax', '100')
    expect(bar).toHaveAttribute('aria-valuetext', '42%')

    const fill = bar.firstElementChild as HTMLElement
    expect(fill).toHaveClass(styles.fill)
    expect(fill.style.getPropertyValue('--tab-progress-percent')).toBe('42%')
  })

  it('renders a 0% determinate wash with aria-valuenow set to 0', () => {
    render(() => (
      <TabProgressWash
        progress={{
          percent: 0,
          indeterminate: false,
          tone: 'neutral',
          label: 'Starting',
          valueText: '0%',
        }}
      />
    ))

    const bar = screen.getByRole('progressbar', { name: 'Starting' })
    expect(bar).toHaveAttribute('aria-valuenow', '0')
    expect((bar.firstElementChild as HTMLElement).style.getPropertyValue('--tab-progress-percent')).toBe('0%')
  })

  it('omits aria-valuenow and marks indeterminate progress cleanly', () => {
    render(() => (
      <TabProgressWash
        progress={{
          percent: undefined,
          indeterminate: true,
          tone: 'neutral',
          label: 'Terminal progress',
          valueText: 'In progress',
        }}
      />
    ))

    const bar = screen.getByRole('progressbar', { name: 'Terminal progress' })
    expect(bar).toHaveAttribute('data-indeterminate', 'true')
    expect(bar).not.toHaveAttribute('aria-valuenow')
    expect(bar).toHaveAttribute('aria-valuetext', 'In progress')
    expect(bar.firstElementChild).toHaveClass(styles.indeterminate)
  })

  it('follows reactive progress and tone transitions in place', () => {
    const [progress, setProgress] = createSignal<TabProgressView>({
      percent: 10,
      indeterminate: false,
      tone: 'neutral',
      label: 'Terminal progress',
      valueText: '10%',
    })
    render(() => <TabProgressWash progress={progress()} />)

    const bar = screen.getByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '10')

    setProgress({
      percent: undefined,
      indeterminate: true,
      tone: 'neutral',
      label: 'Terminal progress',
      valueText: 'In progress',
    })
    expect(bar).not.toHaveAttribute('aria-valuenow')
    expect(bar).toHaveAttribute('data-indeterminate', 'true')

    setProgress({
      percent: 75,
      indeterminate: false,
      tone: 'error',
      label: 'Build failed',
      valueText: '75%',
    })
    expect(bar).toHaveAttribute('data-tone', 'error')
    expect(bar).not.toHaveAttribute('data-indeterminate')
    expect(bar).toHaveAttribute('aria-valuenow', '75')
    expect((bar.firstElementChild as HTMLElement).style.getPropertyValue('--tab-progress-percent')).toBe('75%')
  })
})
