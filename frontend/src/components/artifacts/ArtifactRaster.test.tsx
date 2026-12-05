import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { chars, pngBytes, u32be } from '~/test-support/imageBytes'
import { ArtifactRaster } from './ArtifactRaster'
import { artifactViewState } from './artifactViewState'

function animatedPng(frames: number) {
  return Uint8Array.from([
    ...pngBytes(2, 1),
    8,
    6,
    0,
    0,
    0, // Remaining IHDR fields.
    0,
    0,
    0,
    0, // CRC placeholders. Pixel decoding is replaced below.
    ...u32be(8),
    ...chars('acTL'),
    ...u32be(frames),
    ...u32be(0),
    0,
    0,
    0,
    0,
    ...Array.from({
      length: Math.min(frames, 2),
    }, () => [
      ...u32be(26),
      ...chars('fcTL'),
      ...new Uint8Array(26),
      ...u32be(0),
    ]).flat(),
    ...u32be(0),
    ...chars('IEND'),
    ...u32be(0),
  ])
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactRaster', () => {
  it('refuses an over-limit header before creating a URL or decoding pixels', () => {
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    const bitmap = vi.fn()
    vi.stubGlobal('createImageBitmap', bitmap)
    render(() => <ArtifactRaster bytes={Uint8Array.from(pngBytes(8193, 1))} mediaType="image/png" title="Large" visible />)

    expect(screen.getByRole('status')).toHaveTextContent('Image preview is unavailable')
    expect(screen.queryByRole('img')).toBeNull()
    expect(createUrl).not.toHaveBeenCalled()
    expect(bitmap).not.toHaveBeenCalled()
  })

  it('shows a still poster for APNG until play and revokes the animation when hidden', async () => {
    const animated = animatedPng(2)
    const createUrl = vi.spyOn(URL, 'createObjectURL')
      .mockReturnValueOnce('blob:poster')
      .mockReturnValueOnce('blob:playing')
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL')
    const bitmap = {
      width: 2,
      height: 1,
      close: vi.fn(),
    }
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue(bitmap))
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D)
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([
      Uint8Array.of(9),
    ], { type: 'image/png' })))
    const [visible, setVisible] = createSignal(true)
    render(() => <ArtifactRaster bytes={animated} mediaType="image/png" title="Preview" visible={visible()} />)

    await waitFor(() => expect(screen.getByRole('img', { name: 'Preview' })).toHaveAttribute('src', 'blob:poster'))
    expect(createUrl.mock.calls[0]?.[0]).toHaveProperty('size', 1)
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    expect(screen.getByRole('img', { name: 'Preview' })).toHaveAttribute('src', 'blob:playing')
    expect(createUrl.mock.calls[1]?.[0]).toHaveProperty('size', animated.length)
    expect(revokeUrl).toHaveBeenCalledWith('blob:poster')
    setVisible(false)
    expect(screen.queryByRole('img')).toBeNull()
    expect(revokeUrl).toHaveBeenCalledWith('blob:playing')
    expect(bitmap.close).toHaveBeenCalledOnce()
  })

  it('retains the zoom and gives playback to one view of a revision', async () => {
    const animated = animatedPng(2)
    const view = artifactViewState('test-worker', 'shared-raster')
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({
      width: 2,
      height: 1,
      close: vi.fn(),
    }))
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D)
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([
      Uint8Array.of(9),
    ])))
    const first = render(() => <ArtifactRaster bytes={animated} mediaType="image/png" title="Inline" visible view={view} />)
    await screen.findByRole('img', { name: 'Inline' })
    fireEvent.click(screen.getByRole('button', { name: 'Zoom in' }))
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    await screen.findByRole('button', { name: 'Pause' })
    render(() => <ArtifactRaster bytes={animated} mediaType="image/png" title="Expanded" visible view={view} />)
    const expanded = await screen.findByRole('img', { name: 'Expanded' })
    expect(expanded).toHaveStyle({ width: '150%' })
    fireEvent.click(screen.getByRole('button', { name: 'Play' }))
    expect(screen.getAllByRole('button', { name: 'Pause' })).toHaveLength(1)
    first.unmount()
    expect(screen.getByRole('button', { name: 'Pause' })).toBeEnabled()
  })

  it('shows a poster but refuses animation above the frame work limit', async () => {
    const animated = animatedPng(100_000)
    const createUrl = vi.spyOn(URL, 'createObjectURL')
    vi.stubGlobal('createImageBitmap', vi.fn().mockResolvedValue({
      width: 2,
      height: 1,
      close: vi.fn(),
    }))
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D)
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(new Blob([
      Uint8Array.of(9),
    ])))
    render(() => <ArtifactRaster bytes={animated} mediaType="image/png" title="Large animation" visible />)
    await screen.findByRole('img', { name: 'Large animation' })
    expect(screen.getByRole('button', { name: 'Play' })).toBeDisabled()
    expect(screen.getByRole('status')).toHaveTextContent('Animation exceeds the playback limit')
    expect(createUrl.mock.calls.map(([blob]) => blob instanceof Blob
      ? blob.size
      : undefined)).toEqual([1])
  })
})
