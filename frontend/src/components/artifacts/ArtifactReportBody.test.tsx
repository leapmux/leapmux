import { create, fromJson } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactChartShape, ArtifactReportSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import * as rasterSource from './artifactRasterSource'
import { ArtifactReportBody } from './ArtifactReportBody'
import { compareArtifactCells } from './ArtifactTable'
import { artifactViewState } from './artifactViewState'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('compareArtifactCells', () => {
  it('orders mixed numbers, strings, booleans and blanks consistently', () => {
    const values = [2, 10, '11', false, true, undefined]
    for (let index = 0; index < values.length; index++) {
      const rotated = [
        ...values.slice(index),
        ...values.slice(0, index),
      ]
      expect(rotated.toSorted(compareArtifactCells)).toEqual(values)
    }
  })
})

describe('ArtifactReportBody', () => {
  it('keeps a linked chart and its source table on the same keyboard selection', () => {
    const report = create(ArtifactReportSchema, {
      version: 1,
      title: 'CI queue',
      tables: [
        {
          id: 'timings',
          title: 'Queue timings',
          columns: [
            { id: 'step', label: 'Step' },
            { id: 'seconds', label: 'Seconds' },
          ],
          rows: [
            {
              id: 'r1',
              cells: [
                {
                  value: { case: 'text', value: 'Queued' },
                },
                {
                  value: { case: 'number', value: 12 },
                },
              ],
            },
            {
              id: 'r2',
              cells: [
                {
                  value: { case: 'text', value: 'Running' },
                },
                {
                  value: { case: 'number', value: 5 },
                },
              ],
            },
          ],
        },
      ],
      blocks: [
        {
          id: 'total',
          title: 'Queue size',
          body: {
            case: 'metric',
            value: { label: 'Jobs', value: '2' },
          },
        },
        {
          id: 'bar',
          title: 'Wait time',
          body: {
            case: 'chart',
            value: {
              source: {
                case: 'table',
                value: {
                  tableId: 'timings',
                  labelColumnId: 'step',
                  seriesColumnIds: ['seconds'],
                  shape: ArtifactChartShape.BAR,
                },
              },
            },
          },
        },
      ],
    })
    const view = artifactViewState('chart-test', 'keyboard-link')
    render(() => <ArtifactReportBody report={report} revisionOrdinal={2n} visible view={view} />)
    expect(screen.getAllByText('Wait time', { exact: true })).toHaveLength(1)
    fireEvent.click(screen.getByText('Chart data'))
    const chart = screen.getByRole('group', { name: /Wait time\. Use the arrow keys/u })
    expect(chart).toHaveAttribute('tabindex', '0')
    fireEvent.keyDown(chart, { key: 'End' })
    expect(chart).toHaveAccessibleName('Wait time. Selected Running.')
    expect(screen.getByRole('button', { name: 'Running' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: 'Queued' }))
    expect(chart).toHaveAccessibleName('Wait time. Selected Queued.')
    expect(screen.getByRole('button', { name: 'Running' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('keeps rows and selects a searchable filter whose ID is constructor', () => {
    const report = create(ArtifactReportSchema, {
      title: 'CI queue',
      tables: [
        {
          id: 'jobs',
          title: 'Jobs',
          columns: [
            { id: 'branch', label: 'Branch' },
          ],
          rows: [
            {
              id: 'main',
              cells: [
                {
                  value: { case: 'text', value: 'main' },
                },
              ],
            },
            {
              id: 'test',
              cells: [
                {
                  value: { case: 'text', value: 'test' },
                },
              ],
            },
          ],
        },
      ],
      filters: [
        {
          id: 'constructor',
          tableId: 'jobs',
          columnId: 'branch',
          label: 'Branch',
        },
      ],
      blocks: [
        {
          id: 'table',
          title: 'Jobs',
          body: { case: 'tableId', value: 'jobs' },
        },
      ],
    })
    const view = artifactViewState('chart-test', 'searchable-filter')
    render(() => <ArtifactReportBody report={report} revisionOrdinal={2n} visible view={view} />)
    expect(screen.getByRole('cell', { name: 'main' })).toBeVisible()
    expect(screen.getByRole('cell', { name: 'test' })).toBeVisible()
    const search = screen.getByLabelText('Filter Branch choices')
    expect(search.closest('[popover]')?.tagName).toBe('DIV')
    fireEvent.input(search, {
      target: { value: 'tes' },
    })
    expect(screen.queryByRole('menuitemradio', { name: 'main', hidden: true })).toBeNull()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'test', hidden: true }))
    expect(screen.queryByRole('cell', { name: 'main' })).toBeNull()
    expect(screen.getByRole('cell', { name: 'test' })).toBeVisible()
  })

  it('distinguishes colliding filter labels and selects the corresponding typed rows', () => {
    const report = fromJson(ArtifactReportSchema, {
      version: 1,
      title: 'Typed values',
      tables: [
        {
          id: 'values',
          title: 'Values',
          columns: [
            { id: 'row', label: 'Row' },
            { id: 'value', label: 'Value' },
          ],
          rows: [
            {
              id: 'number',
              cells: [
                { text: 'Numeric zero' },
                { number: 0 },
              ],
            },
            {
              id: 'text',
              cells: [
                { text: 'Text zero' },
                { text: '0' },
              ],
            },
            {
              id: 'missing',
              cells: [
                { text: 'Missing value' },
                {},
              ],
            },
            {
              id: 'blank-label',
              cells: [
                { text: 'Literal blank label' },
                { text: '(Blank)' },
              ],
            },
            {
              id: 'all-label',
              cells: [
                { text: 'Literal all label' },
                { text: 'All' },
              ],
            },
            {
              id: 'quoted-label',
              cells: [
                { text: 'Quoted all label' },
                { text: 'Text "All"' },
              ],
            },
            {
              id: 'empty',
              cells: [
                { text: 'Empty text value' },
                { text: '' },
              ],
            },
            {
              id: 'empty-label',
              cells: [
                { text: 'Literal empty text label' },
                { text: '(Empty text)' },
              ],
            },
            {
              id: 'boolean',
              cells: [
                { text: 'Boolean false' },
                { boolean: false },
              ],
            },
            {
              id: 'text-false',
              cells: [
                { text: 'Text false' },
                { text: 'false' },
              ],
            },
          ],
        },
      ],
      filters: [
        {
          id: 'value',
          tableId: 'values',
          columnId: 'value',
          label: 'Value',
        },
      ],
      blocks: [
        { id: 'table', title: 'Values', tableId: 'values' },
      ],
    })
    const view = artifactViewState('chart-test', 'typed-filter')
    render(() => <ArtifactReportBody report={report} revisionOrdinal={1n} visible view={view} />)

    const choices = [
      ['0', 'Numeric zero'],
      ['Text "0"', 'Text zero'],
      ['(Blank)', 'Missing value'],
      ['Text "(Blank)"', 'Literal blank label'],
      ['Text "All"', 'Literal all label'],
      ['Text "Text \\"All\\""', 'Quoted all label'],
      ['(Empty text)', 'Empty text value'],
      ['Text "(Empty text)"', 'Literal empty text label'],
      ['false', 'Boolean false'],
      ['Text "false"', 'Text false'],
    ] as const
    for (const [label, row] of choices) {
      const option = screen.getByRole('menuitemradio', { name: label, hidden: true })
      expect(option).toHaveTextContent(label)
      fireEvent.click(option)
      expect(option).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByRole('button', { name: `Value ${label}` })).toBeVisible()
      expect(screen.getByRole('cell', { name: row })).toBeVisible()
      expect(screen.getAllByRole('row')).toHaveLength(2)
    }

    fireEvent.click(screen.getByRole('menuitemradio', { name: 'All', hidden: true }))
    expect(screen.getAllByRole('row')).toHaveLength(choices.length + 1)
  })

  it('includes fixed chart data when a report has no declared table', () => {
    const report = create(ArtifactReportSchema, {
      title: 'CI queue',
      blocks: [
        {
          id: 'fixed-chart',
          title: 'Wait time',
          body: {
            case: 'chart',
            value: {
              source: {
                case: 'snapshot',
                value: {
                  title: 'Wait time',
                  shape: ArtifactChartShape.BAR,
                  labels: ['Build'],
                  series: [
                    {
                      id: 'seconds',
                      label: 'Seconds',
                      data: {
                        case: 'values',
                        value: {
                          values: [0],
                        },
                      },
                    },
                  ],
                },
              },
            },
          },
        },
      ],
    })
    const view = artifactViewState('chart-test', 'fixed-data')
    render(() => <ArtifactReportBody report={report} revisionOrdinal={2n} visible view={view} dataOnly />)
    expect(screen.getByRole('region', { name: 'Wait time' })).toBeVisible()
    expect(screen.getAllByText('Wait time', { exact: true })).toHaveLength(1)
    expect(screen.getByRole('cell', { name: '0' })).toBeVisible()
    expect(screen.queryByRole('img')).toBeNull()
  })

  it('keeps each Markdown carousel on its own slide when a report remounts', async () => {
    const carousel = [
      '```carousel',
      'Intro slide',
      '<!-- slide -->',
      'Second slide',
      '```',
    ].join('\n')
    const report = fromJson(ArtifactReportSchema, {
      version: 1,
      title: 'Build report',
      blocks: [
        { id: 'constructor', title: 'Build slides', markdown: carousel },
        { id: 'release', title: 'Release slides', markdown: carousel },
      ],
    })
    const view = artifactViewState('chart-test', 'carousel-blocks')
    const body = () => <ArtifactReportBody report={report} revisionOrdinal={1n} visible view={view} />
    const secondSlide = (blockTitle: string) => within(screen.getByRole('region', { name: blockTitle }))
      .getByRole('button', { name: 'Go to slide 2' })

    const first = render(body)
    await settleWorkerReplies()
    fireEvent.click(secondSlide('Build slides'))
    expect(secondSlide('Build slides')).toHaveAttribute('aria-current', 'true')
    expect(secondSlide('Release slides')).not.toHaveAttribute('aria-current')

    first.unmount()
    render(body)
    await settleWorkerReplies()
    expect(secondSlide('Build slides')).toHaveAttribute('aria-current', 'true')
    expect(secondSlide('Release slides')).not.toHaveAttribute('aria-current')
  })

  it('keeps the current step after remounting a graph whose ID is constructor', () => {
    const report = create(ArtifactReportSchema, {
      title: 'CI queue',
      blocks: [
        {
          id: 'constructor',
          title: 'Queue flow',
          body: {
            case: 'graph',
            value: {
              nodes: [
                { id: 'queue', label: 'Queue' },
              ],
              steps: [
                { id: 'enqueue', label: 'Enqueue', durationMs: 100 },
                { id: 'assign', label: 'Assign', durationMs: 100 },
              ],
            },
          },
        },
      ],
    })
    const view = artifactViewState('chart-test', 'step-key')
    const body = () => <ArtifactReportBody report={report} revisionOrdinal={2n} visible view={view} />
    const first = render(body)
    expect(screen.getByRole('status')).toHaveTextContent('Enqueue')
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(screen.getByRole('status')).toHaveTextContent('Assign')
    first.unmount()
    render(body)
    expect(screen.getByRole('status')).toHaveTextContent('Assign')
  })

  it('renders an ArtifactReportImage block with caption via ArtifactRaster', async () => {
    const pngBytes = new Uint8Array(45)
    pngBytes.set([
      0x89,
      0x50,
      0x4E,
      0x47,
      0x0D,
      0x0A,
      0x1A,
      0x0A,
    ], 0)
    const pngView = new DataView(pngBytes.buffer)
    pngView.setUint32(8, 13)
    pngBytes.set([0x49, 0x48, 0x44, 0x52], 12)
    pngView.setUint32(16, 100)
    pngView.setUint32(20, 60)
    pngView.setUint32(33, 0)
    pngBytes.set([0x49, 0x44, 0x41, 0x54], 37)

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:report-img')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})

    const report = create(ArtifactReportSchema, {
      version: 1,
      title: 'Diagnostic Report',
      blocks: [
        {
          id: 'shot',
          title: 'Settings screenshot',
          body: {
            case: 'image',
            value: {
              data: pngBytes,
              alt: 'Settings page',
              caption: 'Captured at http://localhost:5173/settings (1440×900)',
            },
          },
        },
      ],
    })
    const view = artifactViewState('img-report', 'r1')
    const inspectSpy = vi.spyOn(rasterSource, 'inspectArtifactRaster')
    const [visible, setVisible] = createSignal(false)
    render(() => <ArtifactReportBody report={report} revisionOrdinal={1n} visible={visible()} view={view} />)
    expect(inspectSpy).not.toHaveBeenCalled()

    setVisible(true)
    expect(await screen.findByAltText('Settings page')).toHaveAttribute('src', 'blob:report-img')
    expect(inspectSpy).toHaveBeenCalledOnce()
    expect(screen.getByText('Captured at http://localhost:5173/settings (1440×900)')).toBeVisible()
  })
})
