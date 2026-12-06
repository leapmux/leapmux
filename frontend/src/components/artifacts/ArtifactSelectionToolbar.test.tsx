import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, onTestFinished, vi } from 'vitest'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { ArtifactReportTableSchema, ArtifactTimelineStepSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'
import { ArtifactTable } from './ArtifactTable'
import { ArtifactTimeline } from './ArtifactTimeline'
import { artifactViewState } from './artifactViewState'

function selectionDestination() {
  const insert = vi.fn(() => true)
  return {
    title: 'Build agent',
    insert,
    formatSourcePath: (path: string) => path,
  }
}

describe('artifact selection toolbar', () => {
  it('quotes a stable table row selected after sorting without selecting text', () => {
    const table = create(ArtifactReportTableSchema, {
      id: 'timings',
      title: 'Tasks',
      columns: [
        { id: 'task', label: 'Task' },
        { id: 'time', label: 'Time' },
      ],
      rows: [
        {
          id: 'row-2',
          cells: [
            {
              value: { case: 'text', value: 'Verify' },
            },
            {
              value: { case: 'number', value: 9 },
            },
          ],
        },
        {
          id: 'row-1',
          cells: [
            {
              value: { case: 'text', value: 'Build' },
            },
            {
              value: { case: 'number', value: 0 },
            },
          ],
        },
      ],
    })
    const destination = selectionDestination()
    render(() => (
      <SelectionQuotePopover resolveQuoteContext={resolveArtifactQuoteContext} destination={destination}>
        <section data-artifact-revision="x" data-artifact-title="CI timings" data-artifact-ordinal="2">
          <ArtifactTable table={table} />
        </section>
      </SelectionQuotePopover>
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Task' }))
    const row = screen.getByRole('button', { name: 'Select row 1' })
    row.focus()
    fireEvent.click(row)
    expect(row).toHaveAttribute('aria-pressed', 'true')
    expect(window.getSelection()?.toString()).toBe('')
    expect(screen.getAllByRole('group', { name: 'Selected artifact element' })).toHaveLength(1)
    fireEvent.keyDown(row, { key: 'Tab' })
    const quote = screen.getByRole('button', { name: 'Quote → Build agent' })
    expect(quote).toHaveFocus()
    fireEvent.keyDown(quote, { key: 'Escape' })
    expect(row).toHaveFocus()
    expect(screen.queryByRole('group', { name: 'Selected artifact element' })).not.toBeInTheDocument()

    fireEvent.click(row)
    fireEvent.click(screen.getByRole('button', { name: 'Quote → Build agent' }))
    expect(destination.insert).toHaveBeenCalledExactlyOnceWith('At CI timings v2, row 1:\n\n> Build \\| 0\n\n')
  })

  it('refuses a timeline step that changed to another step with the same label', () => {
    const steps = [
      create(ArtifactTimelineStepSchema, {
        id: 'assign-first',
        label: 'Assign',
        description: 'First runner',
        durationMs: 100,
      }),
      create(ArtifactTimelineStepSchema, {
        id: 'assign-next',
        label: 'Assign',
        description: 'Second runner',
        durationMs: 100,
      }),
    ]
    const [index, setIndex] = createSignal(0)
    const destination = selectionDestination()
    render(() => (
      <SelectionQuotePopover resolveQuoteContext={resolveArtifactQuoteContext} destination={destination}>
        <section data-artifact-revision="timeline" data-artifact-title="CI queue" data-artifact-ordinal="1">
          <ArtifactTimeline steps={steps} index={index()} onStep={setIndex} playback={artifactViewState('worker', 'selection-timeline').playback} visible reducedMotion />
        </section>
      </SelectionQuotePopover>
    ))
    const step = screen.getByRole('button', { name: 'Select timeline step Assign' })
    fireEvent.click(step)
    setIndex(1)
    fireEvent.click(screen.getByRole('button', { name: 'Quote → Build agent' }))
    expect(destination.insert).not.toHaveBeenCalled()

    fireEvent.click(step)
    fireEvent.click(screen.getByRole('button', { name: 'Quote → Build agent' }))
    expect(destination.insert).toHaveBeenCalledExactlyOnceWith('At CI queue v1, Assign:\n\n> Second runner\n\n')
  })

  it('quotes text across revisions without an artifact context', () => {
    const selection = window.getSelection()!
    const rects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [
        { top: 10, right: 10, bottom: 20 },
      ],
    })
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      callback(0)
      return 1
    })
    onTestFinished(() => {
      selection.removeAllRanges()
      vi.restoreAllMocks()
      if (rects)
        Object.defineProperty(Range.prototype, 'getClientRects', rects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    })
    const destination = selectionDestination()
    render(() => (
      <SelectionQuotePopover resolveQuoteContext={resolveArtifactQuoteContext} destination={destination}>
        <p data-artifact-revision="first" data-artifact-title="CI queue" data-artifact-ordinal="1">before</p>
        <p data-artifact-revision="second" data-artifact-title="CI queue" data-artifact-ordinal="2">after</p>
      </SelectionQuotePopover>
    ))
    const first = screen.getByText('before').firstChild!
    const second = screen.getByText('after').firstChild!
    selection.setBaseAndExtent(first, 0, second, 5)
    const text = selection.toString()
    expect(text).toContain('before')
    expect(text).toContain('after')
    fireEvent.mouseUp(screen.getByText('after'))
    fireEvent.click(screen.getByRole('button', { name: 'Quote → Build agent' }))
    expect(destination.insert).toHaveBeenCalledExactlyOnceWith('> before\n> \n> after\n\n')
  })
})
