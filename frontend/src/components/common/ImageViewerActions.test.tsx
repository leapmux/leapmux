import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as fileDownload from '~/lib/fileDownload'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { ImageViewerActions } from './ImageViewerActions'
import * as toast from './Toast'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function preview(width = 640) {
  const image = document.createElement('img')
  Object.defineProperties(image, {
    naturalWidth: { value: width },
    naturalHeight: { value: 360 },
  })
  return image
}

describe('ImageViewerActions', () => {
  it('copies the full image as PNG and leaves the existing artifact download in the header', async () => {
    const image = preview()
    const { context } = installBrowserCanvasStubs()
    const dimensions: number[] = []
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (this: HTMLCanvasElement, callback, type) {
      dimensions.push(this.width, this.height)
      callback(new Blob(['pixels'], { type: type ?? '' }))
    })
    let copied: Blob | undefined
    vi.stubGlobal('ClipboardItem', class {
      constructor(readonly data: Record<string, Promise<Blob>>) {}
    })
    const write = vi.fn(async ([item]: { data: Record<string, Promise<Blob>> }[]) => {
      copied = await item!.data['image/png']
    })
    vi.stubGlobal('navigator', { clipboard: { write } })
    render(() => <ImageViewerActions image={() => image} downloadInHeader />)
    expect(screen.queryByRole('button', { name: 'Download Image' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Copy Image' }))
    await screen.findByRole('button', { name: 'Copied' })
    expect(dimensions).toEqual([640, 360])
    expect(context.drawImage).toHaveBeenCalledWith(image, 0, 0)
    expect(copied?.type).toBe('image/png')
  })

  it.each([0, 100000])('reports an invalid width of %i without allocating a canvas or claiming success', async (width) => {
    const image = preview(width)
    const warning = vi.spyOn(toast, 'showWarnToastWithLoggedCause').mockImplementation(() => {})
    const { context } = installBrowserCanvasStubs()
    vi.stubGlobal('ClipboardItem', class {})
    vi.stubGlobal('navigator', { clipboard: { write: vi.fn() } })
    render(() => <ImageViewerActions image={() => image} />)
    fireEvent.click(screen.getByRole('button', { name: 'Copy Image' }))
    await waitFor(() => expect(warning).toHaveBeenCalledOnce())
    expect(context.drawImage).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Copied' })).toBeNull()
  })

  it('reports a refused clipboard and a failed download, then lets the reader save the original GIF', async () => {
    const image = preview()
    const original = new Blob(['GIF89a'], { type: 'image/gif' })
    const warning = vi.spyOn(toast, 'showWarnToastWithLoggedCause').mockImplementation(() => {})
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockRejectedValueOnce(new Error('Disk full')).mockResolvedValue(null)
    vi.stubGlobal('navigator', { clipboard: undefined })
    render(() => <ImageViewerActions image={() => image} original={original} fileName="/repo/animation.gif" />)
    fireEvent.click(screen.getByRole('button', { name: 'Copy Image' }))
    expect(warning).toHaveBeenCalledOnce()
    const download = screen.getByRole('button', { name: 'Download Image' })
    fireEvent.click(download)
    await waitFor(() => expect(warning).toHaveBeenCalledTimes(2))
    fireEvent.click(download)
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
    expect(save).toHaveBeenLastCalledWith(new TextEncoder().encode('GIF89a'), 'animation.gif', 'image/gif')
  })
})
