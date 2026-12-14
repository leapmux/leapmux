import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, onTestFinished, vi } from 'vitest'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { ArtifactTableDataSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'
import { ArtifactTable } from './ArtifactTable'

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
    const table = create(ArtifactTableDataSchema, {
      title: 'Tasks',
      columns: ['Task', 'Time'],
      rows: [
        {
          id: 'row-2',
          cells: ['Verify', '9'],
        },
        {
          id: 'row-1',
          cells: ['Build', '0'],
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

  it('refuses a reused row element whose data-artifact-element-id changed while keeping the same label', () => {
    const host = document.createElement('section')
    host.dataset.artifactRevision = 'rev-1'
    host.dataset.artifactTitle = 'Metrics'
    host.dataset.artifactOrdinal = '2'
    const row = document.createElement('tr')
    row.dataset.artifactElement = 'row 1'
    row.dataset.artifactElementId = 'row-1'
    row.textContent = 'Build | 12ms'
    host.appendChild(row)
    document.body.appendChild(host)
    onTestFinished(() => host.remove())

    const range = document.createRange()
    range.selectNodeContents(row)
    const ctx = resolveArtifactQuoteContext([range])
    expect(ctx?.element).toBe('row 1')
    expect(ctx?.isCurrent()).toBe(true)

    row.dataset.artifactElementId = 'row-2'
    expect(ctx?.isCurrent()).toBe(false)
  })
})
