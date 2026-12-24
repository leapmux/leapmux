import type { SpanBridgeEntry } from '~/components/chat/widgets/SpanLineGapBridges'
import type { SpanLine } from '~/components/chat/widgets/SpanLines'
import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { SpanLineGapBridges } from '~/components/chat/widgets/SpanLineGapBridges'
import { bodySpanKey, shouldConnectSpanLineTop, spanColorKey, SpanLines } from '~/components/chat/widgets/SpanLines'
import { spanLineActivePassthrough, spanLineColors, spanLineConnector, spanPassthroughColors } from '~/components/chat/widgets/SpanLines.css'
import { COL_SPACING, LINE_THICKNESS, NO_SPAN_MARGIN, ROW_BLEED_LEFT_VAR, rowBleedLeftStyle, spanColumnCenterX, spanLinesReservedWidth } from '~/components/chat/widgets/SpanLines.geometry'

describe('SpanLines', () => {
  it('renders nothing when lines array is empty', () => {
    const { container } = render(() => (
      <SpanLines lines={[]} />
    ))
    // The <Show> guard prevents rendering when lines is empty.
    expect(container).toBeEmptyDOMElement()
  })

  it('renders a container with one column per line entry', () => {
    const { container } = render(() => (
      <SpanLines
        lines={[
          { span_id: 'span-A', color: 0, type: 'active' },
        ]}
      />
    ))
    // Should render a container div with one child (the column).
    const wrapper = container.firstElementChild
    expect(wrapper).toBeInTheDocument()
    expect(wrapper!.children).toHaveLength(1)
    expect(wrapper!.firstElementChild).toHaveAttribute('data-span-line-column', '0')
  })

  // `line.type` comes off the worker's `span_lines` payload. A bare index answered
  // `Object.prototype.toString` for a type spelled that way -- a truthy value, so the
  // `||` fallback never ran and the function's source text landed in `class`.
  it.each([
    'toString',
    'constructor',
    'valueOf',
    'hasOwnProperty',
  ])(
    'falls back to the active style for the type %s, which names an Object.prototype member',
    (type) => {
      const columnClass = (lineType: string): string => {
        const { container } = render(() => (
          <SpanLines lines={[
            { span_id: 'span-A', color: 1, type: lineType as SpanLine['type'] },
          ]}
          />
        ))
        const wrapper = container.firstElementChild!
        return wrapper.firstElementChild!.className
      }
      const fallback = columnClass(type)
      expect(fallback).not.toContain('function')
      expect(fallback).not.toContain('native code')
      expect(fallback).toBe(columnClass('active'))
    },
  )

  it('renders correct number of columns with null entries', () => {
    const { container } = render(() => (
      <SpanLines
        lines={[
          { span_id: 'span-A', color: 0, type: 'active' },
          null,
          { span_id: 'span-B', color: 1, type: 'active' },
        ]}
      />
    ))
    const wrapper = container.firstElementChild
    expect(wrapper).toBeInTheDocument()
    // 3 columns: connected, empty, active
    expect(wrapper!.children).toHaveLength(3)
  })

  it('renders columns for parallel spans', () => {
    const { container } = render(() => (
      <SpanLines
        lines={[
          { span_id: 'span-A', color: 0, type: 'active' },
          { span_id: 'span-B', color: 1, type: 'active' },
          { span_id: 'span-C', color: 2, type: 'active' },
        ]}
      />
    ))
    const wrapper = container.firstElementChild
    expect(wrapper).toBeInTheDocument()
    expect(wrapper!.children).toHaveLength(3)
  })

  it('bridges only continuing vertical span columns across the inter-row gap', () => {
    // The gap segments render in the SpanLineGapBridges overlay (outside the
    // paint-contained rows), not as in-row overhang. Column 0 ended in the
    // previous row (connector_end has no bottom continuation); column 1
    // continues, so exactly one bridge renders — at that column's center.
    const entries: SpanBridgeEntry[] = [
      {
        rowId: 'm1',
        message: {},

        parsedSpanLines: [
          { span_id: 'span-A', color: 1, type: 'connector_end' },
          {
            span_id: 'span-B',
            color: 2,
            type: 'active_passthrough',
            passthrough_color: 1,
          },
        ],
      },
      {
        rowId: 'm2',
        message: {},

        parsedSpanLines: [
          null,
          { span_id: 'span-B', color: 2, type: 'active' },
        ],
      },
    ]
    const { container } = render(() => (
      <SpanLineGapBridges
        entries={entries}
        precedingEntry={undefined}
        topOf={id => (id === 'm2'
          ? 240
          : 120)}
        hiddenOf={() => false}
        gapAboveOf={() => 8}
      />
    ))

    // m1 has no predecessor, so it earns no anchor; m2's column 1 continues.
    expect(container.querySelector('[data-span-gap-bridges-for="m1"]')).toBeNull()
    const anchor = container.querySelector('[data-span-gap-bridges-for="m2"]') as HTMLElement
    expect(anchor).toBeInTheDocument()
    expect(anchor.style.transform).toBe('translateY(240px)')
    const bridges = [...anchor.children] as HTMLElement[]
    expect(bridges).toHaveLength(1)
    expect(bridges[0]?.style.left).toBe(`${spanColumnCenterX(1) - LINE_THICKNESS / 2}px`)
    expect(bridges[0]).toHaveAttribute('data-span-gap-bridge-segment', '1')
  })

  it('draws one bridge per continuing column', () => {
    const lineA = { span_id: 'span-A', color: 1, type: 'active' } as const
    const lineB = { span_id: 'span-B', color: 2, type: 'active' } as const
    const entries: SpanBridgeEntry[] = [
      {
        rowId: 'm6',
        message: {},

        parsedSpanLines: [lineA, lineB],
      },
    ]
    const { container } = render(() => (
      <SpanLineGapBridges
        entries={entries}
        precedingEntry={{
          rowId: 'm5',
          message: {},

          parsedSpanLines: [lineA, lineB],
        }}
        topOf={() => 300}
        hiddenOf={() => false}
        gapAboveOf={() => 8}
      />
    ))
    const anchor = container.querySelector('[data-span-gap-bridges-for="m6"]') as HTMLElement
    const bridges = [...anchor.children] as HTMLElement[]
    expect(bridges).toHaveLength(2)
    expect(bridges[0]?.style.left).toBe(`${spanColumnCenterX(0) - LINE_THICKNESS / 2}px`)
    expect(bridges[1]?.style.left).toBe(`${spanColumnCenterX(1) - LINE_THICKNESS / 2}px`)
  })

  it('hides a bridge while its row is hidden-until-measured', () => {
    const line = { span_id: 'span-A', color: 1, type: 'active' } as const
    const entries: SpanBridgeEntry[] = [
      {
        rowId: 'm3',
        message: {},

        parsedSpanLines: [line],
      },
    ]
    const { container } = render(() => (
      <SpanLineGapBridges
        entries={entries}
        precedingEntry={{
          rowId: 'm2',
          message: {},

          parsedSpanLines: [line],
        }}
        topOf={() => 100}
        hiddenOf={() => true}
        gapAboveOf={() => 8}
      />
    ))
    const anchor = container.querySelector('[data-span-gap-bridges-for="m3"]') as HTMLElement
    expect(anchor.style.visibility).toBe('hidden')
    expect(anchor.children).toHaveLength(1)
  })

  it('connects via the preceding tool body key even when that row has no matching column', () => {
    const entries: SpanBridgeEntry[] = [
      {
        rowId: 'm4',
        message: {},

        parsedSpanLines: [
          { span_id: 'span-tool', color: 3, type: 'connector_end' },
        ],
      },
    ]
    const { container } = render(() => (
      <SpanLineGapBridges
        entries={entries}
        precedingEntry={{
          // A tool_use body: its bottom border is the span's rail, so the
          // closing row below connects via the body key, not a column match.
          rowId: 'm3',
          message: { spanColor: 3 },
          openingSpanId: 'span-tool',
          parsedSpanLines: [],
        }}
        topOf={() => 60}
        hiddenOf={() => false}
        gapAboveOf={() => 8}
      />
    ))
    const anchor = container.querySelector('[data-span-gap-bridges-for="m4"]') as HTMLElement
    expect(anchor.children).toHaveLength(1)
    expect((anchor.children[0] as HTMLElement).style.left).toBe(`${spanColumnCenterX(0) - LINE_THICKNESS / 2}px`)
  })

  it('treats connector_end as a top connector but not a bottom continuation', () => {
    expect(shouldConnectSpanLineTop(
      { span_id: 'span-A', color: 1, type: 'connector_end' },
      { span_id: 'span-A', color: 1, type: 'active' },
    )).toBe(true)

    expect(shouldConnectSpanLineTop(
      { span_id: 'span-A', color: 1, type: 'active' },
      { span_id: 'span-A', color: 1, type: 'connector_end' },
    )).toBe(false)
  })

  it('connects a closing row to the previous tool body border for the same span', () => {
    const previousToolBodyKey = bodySpanKey('span-tool', 3)

    expect(shouldConnectSpanLineTop(
      { span_id: 'span-tool', color: 3, type: 'connector_end' },
      { span_id: 'span-parent', color: 1, type: 'active' },
      previousToolBodyKey,
    )).toBe(true)

    expect(shouldConnectSpanLineTop(
      { span_id: 'span-other', color: 4, type: 'connector_end' },
      { span_id: 'span-parent', color: 1, type: 'active' },
      previousToolBodyKey,
    )).toBe(false)
  })

  it('renders a connector and active passthrough for a control response and bridges parallel spans continuously', () => {
    const entries: SpanBridgeEntry[] = [
      {
        rowId: 't0',
        openingSpanId: 's0',
        message: { spanColor: 1 },
        parsedSpanLines: [],
      },
      {
        rowId: 't1',
        openingSpanId: 's1',
        message: { spanColor: 2 },
        parsedSpanLines: [
          { span_id: 's0', color: 1, type: 'active' },
        ],
      },
      {
        rowId: 'cr',
        message: {},
        parsedSpanLines: [
          { span_id: 's0', color: 1, type: 'connector' },
          {
            span_id: 's1',
            color: 2,
            type: 'active_passthrough',
            passthrough_color: 1,
          },
        ],
      },
      {
        rowId: 'r0',
        message: { spanColor: 1 },
        parsedSpanLines: [
          { span_id: 's0', color: 1, type: 'connector_end' },
          {
            span_id: 's1',
            color: 2,
            type: 'active_passthrough',
            passthrough_color: 1,
          },
        ],
      },
      {
        rowId: 'next',
        message: {},
        parsedSpanLines: [
          null,
          { span_id: 's1', color: 2, type: 'active' },
        ],
      },
    ]

    const controlLines = entries[2]!.parsedSpanLines
    const { container: linesContainer } = render(() => <SpanLines lines={controlLines} />)
    const linesWrapper = linesContainer.firstElementChild as HTMLElement
    expect(linesWrapper).toBeInTheDocument()
    expect(linesWrapper.children).toHaveLength(2)
    const col0 = linesWrapper.children[0] as HTMLElement
    const col1 = linesWrapper.children[1] as HTMLElement
    expect(col0).toHaveAttribute('data-span-line-column', '0')
    expect(col0.className).toContain(spanLineConnector)
    expect(col0.className).toContain(spanLineColors[spanColorKey(1)]!)
    expect(col1).toHaveAttribute('data-span-line-column', '1')
    expect(col1.className).toContain(spanLineActivePassthrough)
    expect(col1.className).toContain(spanLineColors[spanColorKey(2)]!)
    expect(col1.className).toContain(spanPassthroughColors[spanColorKey(1)]!)

    const tops: Record<string, number> = {
      t0: 0,
      t1: 40,
      cr: 80,
      r0: 120,
      next: 160,
    }
    const { container: bridgeContainer } = render(() => (
      <SpanLineGapBridges
        entries={entries}
        precedingEntry={undefined}
        topOf={id => tops[id] ?? 0}
        hiddenOf={() => false}
        gapAboveOf={() => 8}
      />
    ))

    const segmentsFor = (rowId: string): string[] => {
      const anchor = bridgeContainer.querySelector(`[data-span-gap-bridges-for="${rowId}"]`)
      if (!anchor)
        return []
      return [...anchor.children].map(el => el.getAttribute('data-span-gap-bridge-segment') ?? '')
    }

    expect(segmentsFor('t0')).toEqual([])
    expect(segmentsFor('t1')).toEqual(['0'])
    expect(segmentsFor('cr')).toEqual(['0', '1'])
    expect(segmentsFor('r0')).toEqual(['0', '1'])
    expect(segmentsFor('next')).toEqual(['1'])
  })
})

describe('rowBleedLeftStyle', () => {
  it('folds the rails width into the distance to the panel edge', () => {
    // A bleeding child cannot assume the bare gutter: the rails push the row's
    // content column right, and only the row knows by how much. Getting this
    // wrong is exactly what stopped a bleed short of the edge on a span row.
    for (const lineCount of [0, 1, 2, 5]) {
      expect(rowBleedLeftStyle(lineCount)).toEqual({
        [ROW_BLEED_LEFT_VAR]: `calc(var(--chat-pad-left, 0px) + ${spanLinesReservedWidth(lineCount)}px)`,
      })
    }
  })

  it('grows with each rail, by exactly one column spacing', () => {
    const at = (n: number) => {
      // `rowBleedLeftStyle` always sets the var and the pattern always matches
      // its value; `?.` and `?? ''` are the type-level guards alone.
      return Number.parseInt(rowBleedLeftStyle(n)[ROW_BLEED_LEFT_VAR]?.match(/\+ (\d+)px/)?.[1] ?? '', 10)
    }
    expect(at(1) - at(0)).toBe(COL_SPACING)
    expect(at(3) - at(2)).toBe(COL_SPACING)
  })

  it('reserves the no-rail inset for a row with no span lines', () => {
    // The railless wrapper carries margin-left: NO_SPAN_MARGIN, so the distance
    // to the edge must include that same pixel.
    expect(rowBleedLeftStyle(0)[ROW_BLEED_LEFT_VAR]).toContain(`+ ${NO_SPAN_MARGIN}px`)
  })
})
