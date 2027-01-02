import type { ComponentProps } from 'solid-js'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { MediaRecordingSummarySchema } from '~/generated/proto/leapmux/v1/media_pb'
import { RecordingsSection } from './RecordingsSection'

function renderSection(props: Partial<ComponentProps<typeof RecordingsSection>> = {}) {
  const onPlay = vi.fn()
  render(() => <RecordingsSection recordings={[]} error={undefined} testIdPrefix="computer" onPlay={onPlay} {...props} />)
  return onPlay
}

const FINISHED = create(MediaRecordingSummarySchema, { recordingId: 'rec-1', startUnixMs: 1_000n, endUnixMs: 66_000n, frameCount: 5 })

describe('RecordingsSection', () => {
  it('plays a finished recording, and states its length', () => {
    const onPlay = renderSection({ recordings: [FINISHED] })
    expect(screen.getByTestId('computer-recording')).toHaveTextContent('· 01:05')
    fireEvent.click(screen.getByTestId('computer-recording-play'))
    expect(onPlay).toHaveBeenCalledExactlyOnceWith(FINISHED)
  })

  it.each([
    ['that still runs', { endUnixMs: 0n }, 'The recording still runs. Stop it to play it.'],
    ['without a frame', { frameCount: 0 }, 'The recording holds no frame.'],
  ])('disables Play for a recording %s, and says why', (_name, fields, reason) => {
    renderSection({ recordings: [{ ...FINISHED, ...fields }] })
    expect(screen.getByTestId('computer-recording-play')).toBeDisabled()
    expect(screen.getByTestId('computer-recording-play')).toHaveAccessibleDescription(reason)
  })

  it('shows nothing for a tab without a recording, and an error also without one', () => {
    renderSection()
    expect(screen.queryByTestId('computer-recordings')).toBeNull()
    renderSection({ error: 'Cannot list the recordings: the disk is full' })
    expect(screen.getByRole('alert')).toHaveTextContent('the disk is full')
  })
})
