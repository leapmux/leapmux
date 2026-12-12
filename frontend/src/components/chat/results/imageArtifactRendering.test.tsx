import type { DiscoveredArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { render, screen, waitFor } from '@solidjs/testing-library'
import { batch, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as rasterSource from '~/components/artifacts/artifactRasterSource'
import { MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { ArtifactKind, DiscoveredArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import * as imageBlocks from '~/lib/imageBlocks'
import * as imageDimensions from '~/lib/imageDimensions'
import { classSelector } from '~/test-support/composedClass'
import { testImageActions } from '~/test-support/imageActions'
import { jpegBytes } from '~/test-support/imageBytes'
import { toolImageBox } from '../toolStyles.css'
import { ArtifactImageResultView } from './imageResult'

const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aCgkAAAAASUVORK5CYII='
const gif = 'R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAAAAAALAAAAAABAAEAAAICRAEAIfkEAQAAAAAsAAAAAAEAAQAAAgJEADs='

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactImageResultView', () => {
  it('falls back to legacy ImageResultView handling for an image larger than the artifact limit', () => {
    const image = new Uint8Array(MAX_ARTIFACT_SOURCE_BYTES + 16)
    image.set(jpegBytes(2, 1))
    const data = uint8ArrayToBase64(image)
    render(() => (
      <ArtifactImageResultView
        source={{ data, mimeType: 'image/jpeg' }}
        index={3}
        actions={testImageActions({
          openImage: vi.fn(),
        })}
        artifact={{
          workerId: 'worker',
          workspaceId: 'workspace',
          messageId: 'message',
          messageSeq: 2n,
          lookup: () => undefined,
          retry: vi.fn(),
          failed: () => false,
          visible: () => true,
        }}
      />
    ))
    expect(screen.getByText('[image: image/jpeg — too large to render inline]')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Open in tab' })).toBeNull()
  })

  it('suppresses the legacy image action after the exact saved occurrence is available', () => {
    const [saved, setSaved] = createSignal<DiscoveredArtifactRevision>()
    render(() => (
      <ArtifactImageResultView
        source={{ data: png, mimeType: 'image/png' }}
        index={2}
        actions={testImageActions({
          openImage: vi.fn(),
        })}
        artifact={{
          workerId: 'worker',
          workspaceId: 'workspace',
          messageId: 'message',
          messageSeq: 2n,
          lookup: locator => locator === 'image:v1:2'
            ? saved()
            : undefined,
          open: vi.fn(),
          retry: vi.fn(),
          failed: () => false,
          visible: () => true,
        }}
      />
    ))
    expect(screen.getByRole('button', { name: 'Open image' })).toBeVisible()
    setSaved(create(DiscoveredArtifactRevisionSchema, {
      blockLocator: 'image:v1:2',
      result: {
        case: 'view',
        value: {
          revision: {
            ref: { artifactId: 'artifact', revisionId: 'revision' },
            kind: ArtifactKind.IMAGE,
          },
          source: {
            reference: { case: 'messageId', value: 'message' },
          },
        },
      },
    }))
    expect(screen.queryByRole('button', { name: 'Open image' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Open in tab' })).toBeVisible()
  })

  it('reserves hidden GIF geometry before decoding or inspecting frames in the visible copy', async () => {
    const [visible, setVisible] = createSignal(true)
    const [premeasure, setPremeasure] = createSignal(true)
    const pngPoster = new Blob([
      Uint8Array.of(1),
    ], { type: 'image/png' })
    const bitmap = vi.fn().mockResolvedValue({
      width: 1,
      height: 1,
      close: vi.fn(),
    })
    vi.stubGlobal('createImageBitmap', bitmap)
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D)
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(pngPoster))
    const url = vi.spyOn(URL, 'createObjectURL')
    const decode = vi.spyOn(imageBlocks, 'decodeImageBytes')
    const inspectFrames = vi.spyOn(rasterSource, 'inspectArtifactRaster')
    const { container } = render(() => (
      <ArtifactImageResultView
        source={{ data: gif, mimeType: 'image/gif' }}
        premeasure={premeasure()}
        index={0}
        actions={testImageActions({
          openImage: vi.fn(),
        })}
        artifact={{
          workerId: 'worker',
          workspaceId: 'workspace',
          messageId: 'animated-message',
          messageSeq: 3n,
          lookup: () => undefined,
          retry: vi.fn(),
          failed: () => false,
          visible,
        }}
      />
    ))
    const expectHiddenRaster = () => {
      expect(decode).not.toHaveBeenCalled()
      expect(inspectFrames).not.toHaveBeenCalled()
      expect(container.querySelector('[aria-hidden="true"]')).toHaveStyle({ 'aspect-ratio': '1 / 1' })
      expect(screen.queryByRole('img')).toBeNull()
      expect(bitmap).not.toHaveBeenCalled()
      expect(url).not.toHaveBeenCalled()
    }
    expectHiddenRaster()
    batch(() => {
      setVisible(false)
      setPremeasure(false)
    })
    expectHiddenRaster()
    setVisible(true)
    await waitFor(() => expect(url).toHaveBeenCalledWith(pngPoster))
    expect(decode).toHaveBeenCalledWith({ data: gif, mimeType: 'image/gif' })
    expect(inspectFrames).toHaveBeenCalledExactlyOnceWith(expect.any(Uint8Array), 'image/gif')
    expect(screen.getByRole('button', { name: 'Open image' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Play' })).toBeInTheDocument()
    expect(screen.getByRole('img')).not.toHaveAttribute('src', expect.stringContaining('data:image/gif'))
  })

  it('reserves stated hidden raster dimensions without inspecting the header', () => {
    const sniff = vi.spyOn(imageDimensions, 'sniffImageDimensionsFromBase64')
    const { container } = render(() => (
      <ArtifactImageResultView
        source={{
          url: `data:image/png;base64,${png}`,
          dimensions: { width: 20, height: 10 },
        }}
        premeasure
        index={0}
        artifact={{
          workerId: 'worker',
          workspaceId: 'workspace',
          messageId: 'image-message',
          messageSeq: 4n,
          lookup: () => undefined,
          retry: vi.fn(),
          failed: () => false,
          visible: () => true,
        }}
      />
    ))
    expect(container.querySelector(classSelector(toolImageBox))).toHaveAttribute('aria-hidden', 'true')
    expect(container.querySelector('[aria-hidden="true"]')).toHaveStyle({ 'aspect-ratio': '20 / 10' })
    expect(sniff).not.toHaveBeenCalled()
    expect(screen.queryByRole('img')).toBeNull()
  })
})
