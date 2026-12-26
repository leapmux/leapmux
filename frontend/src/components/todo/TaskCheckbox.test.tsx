import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { TaskCheckbox } from '~/components/todo/TaskCheckbox'

describe('TaskCheckbox', () => {
  it('renders a distinct unfinished glyph with an accessible blocked status', () => {
    const { getByRole, container } = render(() => <TaskCheckbox status="blocked" />)
    expect(getByRole('img', { name: 'Blocked' })).toBeVisible()
    const checkbox = container.querySelector('[data-task-checkbox="blocked"]')
    expect(checkbox?.querySelector('rect')).not.toBeNull()
    expect(checkbox?.querySelector('path')).not.toBeNull()
    expect(checkbox?.querySelector('polyline')).toBeNull()
  })

  it('renders an empty checkbox for pending', () => {
    const { container } = render(() => <TaskCheckbox status="pending" />)
    const box = container.querySelector('[data-task-checkbox="pending"]')
    expect(box).toBeTruthy()
    expect(box?.querySelector('polyline')).toBeNull()
    expect(box?.querySelector('path')).toBeNull()
  })

  it('renders the checkmark polyline for completed', () => {
    const { container } = render(() => <TaskCheckbox status="completed" />)
    const box = container.querySelector('[data-task-checkbox="completed"]')
    expect(box).toBeTruthy()
    const poly = box?.querySelector('polyline')
    expect(poly?.getAttribute('points')).toBe('20 6 9 17 4 12')
  })

  it('renders the X glyph for deleted', () => {
    const { container } = render(() => <TaskCheckbox status="deleted" />)
    const box = container.querySelector('[data-task-checkbox="deleted"]')
    expect(box).toBeTruthy()
    const path = box?.querySelector('path')
    expect(path?.getAttribute('d')).toBe('M6 6 L18 18 M18 6 L6 18')
  })

  it('renders a distinct exclamation glyph with an accessible failed status', () => {
    const { getByRole, container } = render(() => <TaskCheckbox status="failed" />)
    expect(getByRole('img', { name: 'Failed' })).toBeVisible()
    const box = container.querySelector('[data-task-checkbox="failed"]')
    expect(box?.querySelector('rect')).not.toBeNull()
    expect(box?.querySelector('path')?.getAttribute('d')).toBe('M12 6 V13')
    expect(box?.querySelector('circle')).not.toBeNull()
  })

  it('renders a muted dash glyph with an accessible skipped status', () => {
    const { getByRole, container } = render(() => <TaskCheckbox status="skipped" />)
    expect(getByRole('img', { name: 'Skipped' })).toBeVisible()
    const box = container.querySelector('[data-task-checkbox="skipped"]')
    expect(box?.querySelector('rect')).not.toBeNull()
    expect(box?.querySelector('path')?.getAttribute('d')).toBe('M6 12 H18')
  })

  it('renders the marching-ants rect for in_progress that fills the box', () => {
    const { container } = render(() => <TaskCheckbox status="in_progress" />)
    const box = container.querySelector('[data-task-checkbox="in_progress"]')
    expect(box).toBeTruthy()
    const rect = box?.querySelector('rect')
    expect(rect).toBeTruthy()
    // The rect occupies the full 24-unit viewBox (inset by half the
    // stroke width so the outer edge of the stroke is flush with the
    // SVG boundary).
    expect(rect?.getAttribute('width')).toBe('22.5')
  })
})
