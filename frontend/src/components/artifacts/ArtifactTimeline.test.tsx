import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactTimelineStepSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { ArtifactTimeline } from './ArtifactTimeline'
import { artifactViewState } from './artifactViewState'

afterEach(() => {
  vi.useRealTimers()
})

describe('ArtifactTimeline', () => {
  it('shares playback between viewers and leaves both paused after hiding', () => {
    vi.useFakeTimers()
    const { playback } = artifactViewState('worker-1', 'timeline-test')
    const steps = ['Queue', 'Run', 'Finish'].map((label, index) => create(ArtifactTimelineStepSchema, {
      id: String(index),
      label,
      description: `Step ${index + 1}`,
      durationMs: 250,
    }))
    const [first, setFirst] = createSignal(0)
    const [second, setSecond] = createSignal(0)
    const [visible, setVisible] = createSignal(true)
    render(() => (
      <>
        <section aria-label="First preview">
          <ArtifactTimeline steps={steps} index={first()} onStep={setFirst} visible={visible()} reducedMotion={false} playback={playback} />
        </section>
        <section aria-label="Second preview">
          <ArtifactTimeline steps={steps} index={second()} onStep={setSecond} visible={visible()} reducedMotion={false} playback={playback} />
        </section>
      </>
    ))
    const firstPreview = within(screen.getByRole('region', { name: 'First preview' }))
    const secondPreview = within(screen.getByRole('region', { name: 'Second preview' }))
    expect(firstPreview.getByText('Step 1 of 3')).toBeVisible()
    fireEvent.click(firstPreview.getByRole('button', { name: 'Play' }))
    fireEvent.click(secondPreview.getByRole('button', { name: 'Play' }))
    vi.advanceTimersByTime(250)
    expect(firstPreview.getByRole('status')).toHaveTextContent('Queue')
    expect(secondPreview.getByRole('status')).toHaveTextContent('Run')
    expect(secondPreview.getByText('Step 2 of 3')).toBeVisible()
    setVisible(false)
    vi.advanceTimersByTime(500)
    expect(secondPreview.getByRole('status')).toHaveTextContent('Run')
    setVisible(true)
    expect(secondPreview.getByRole('button', { name: 'Play' })).toBeInTheDocument()
    fireEvent.click(secondPreview.getByRole('button', { name: 'Next' }))
    expect(secondPreview.getByRole('status')).toHaveTextContent('Finish')
  })
})
