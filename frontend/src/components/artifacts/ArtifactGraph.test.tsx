import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactReportGraphSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactGraph } from './ArtifactGraph'
import { artifactViewState } from './artifactViewState'

afterEach(() => vi.useRealTimers())

describe('ArtifactGraph', () => {
  it('advances manually and by playback across steps for the same row', () => {
    vi.useFakeTimers()
    const graph = create(ArtifactReportGraphSchema, {
      steps: [
        {
          id: 'enqueue',
          label: 'Enqueue',
          durationMs: 100,
          rowId: 'job',
        },
        {
          id: 'assign',
          label: 'Assign',
          durationMs: 100,
          rowId: 'job',
        },
        {
          id: 'execute',
          label: 'Execute',
          durationMs: 100,
          rowId: 'job',
        },
      ],
    })
    const view = artifactViewState('graph-test', 'repeated-row')
    const [index, setIndex] = createSignal(0)
    const [visible, setVisible] = createSignal(true)
    render(() => (
      <ArtifactGraph
        graph={graph}
        title="CI queue"
        index={index()}
        onStep={setIndex}
        selectedRowId="job"
        visible={visible()}
        reducedMotion={false}
        playback={view.playback}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(screen.getByRole('status')).toHaveTextContent('Assign')
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    vi.advanceTimersByTime(100)
    expect(screen.getByRole('status')).toHaveTextContent('Execute')
    setVisible(false)
    expect(screen.getByRole('button', { name: 'Play' })).toBeInTheDocument()
  })

  it('keeps parallel edges in the drawing and lists isolated nodes in the description', () => {
    const graph = create(ArtifactReportGraphSchema, {
      nodes: [
        { id: 'isolated', label: 'Isolated runner' },
        { id: 'source', label: 'Enqueue' },
        { id: 'target', label: 'Assign' },
      ],
      edges: Array.from({ length: 24 }, (_, index) => ({
        id: `edge-${index}`,
        from: 'source',
        to: 'target',
      })),
      steps: [
        {
          id: 'enqueue',
          label: 'Enqueue',
          description: 'The job enters the queue.',
          durationMs: 100,
        },
        {
          id: 'assign',
          label: 'Assign',
          description: 'A runner claims the job.',
          durationMs: 100,
        },
      ],
    })
    const view = artifactViewState('graph-test', 'edge-extents')
    const { container } = render(() => (
      <ArtifactGraph
        graph={graph}
        title="CI queue"
        index={0}
        onStep={() => undefined}
        visible
        reducedMotion
        playback={view.playback}
      />
    ))
    const canvas = screen.getByRole('img', { name: 'CI queue' })
    const [x, y, width, height] = (canvas.getAttribute('viewBox') ?? '').split(' ').map(Number)
    const curves = container.querySelectorAll('path[marker-end]')
    expect(curves).toHaveLength(24)
    for (const curve of curves) {
      const numbers = (curve.getAttribute('d') ?? '').match(/-?\d+(?:\.\d+)?/g)?.map(Number) ?? []
      for (let i = 0; i < numbers.length; i += 2) {
        expect(numbers[i]).toBeGreaterThan(x!)
        expect(numbers[i]).toBeLessThan(x! + width!)
        expect(numbers[i + 1]).toBeGreaterThan(y!)
        expect(numbers[i + 1]).toBeLessThan(y! + height!)
      }
    }
    expect(container.querySelector('details')).toHaveTextContent('Isolated runner')
    const steps = container.querySelectorAll('ol[aria-label="Timeline steps"] > li')
    expect(Array.from(steps, item => item.textContent)).toEqual([
      'Enqueue: The job enters the queue.',
      'Assign: A runner claims the job.',
    ])
  })
})
