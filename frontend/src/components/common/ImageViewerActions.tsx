import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import Download from 'lucide-solid/icons/download'
import { createSignal, onCleanup, Show } from 'solid-js'
import { withinRasterLimits } from '~/components/artifacts/artifactRasterSource'
import { saveBytesFile } from '~/lib/fileDownload'
import { imageDownloadName } from '~/lib/fileType'
import { decodeImageBytes } from '~/lib/imageBlocks'
import { IconButton, IconButtonState } from './IconButton'
import { showWarnToastWithLoggedCause } from './Toast'

/** Copy the whole image at its natural size, independent of the viewport transform. */
async function renderPng(image: HTMLImageElement): Promise<Blob> {
  const { naturalWidth, naturalHeight } = image
  if (!withinRasterLimits(naturalWidth, naturalHeight))
    throw new Error('The image dimensions are outside the supported range.')
  const canvas = document.createElement('canvas')
  canvas.width = naturalWidth
  canvas.height = naturalHeight
  try {
    const context = canvas.getContext('2d')
    if (!context)
      throw new Error('The browser could not create a canvas.')
    context.drawImage(image, 0, 0)
    const png = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/png'))
    if (!png)
      throw new Error('The browser could not create a PNG.')
    return png
  }
  finally {
    canvas.width = 0
    canvas.height = 0
  }
}

export function ImageViewerActions(props: {
  image: () => HTMLImageElement | undefined
  original?: Blob | undefined
  fileName?: string | undefined
  /** Artifact tabs already offer Download Original in their header. */
  downloadInHeader?: boolean | undefined
}) {
  const [copied, setCopied] = createSignal(false)
  const [saving, setSaving] = createSignal(false)
  let reset: ReturnType<typeof setTimeout> | undefined
  onCleanup(() => clearTimeout(reset))

  const copy = async () => {
    const image = props.image()
    if (!image)
      return
    try {
      // Start the clipboard write in the click handler. WebKit loses user
      // activation if we await the PNG before calling write.
      if (!navigator.clipboard?.write || typeof ClipboardItem === 'undefined')
        throw new Error('The browser does not support copying images.')
      const png = renderPng(image)
      await Promise.all([
        png,
        navigator.clipboard.write([new ClipboardItem({ 'image/png': png })]),
      ])
      clearTimeout(reset)
      setCopied(true)
      reset = setTimeout(setCopied, 2000, false)
    }
    catch (error) {
      showWarnToastWithLoggedCause('Could not copy the image. Try downloading it instead.', error)
    }
  }

  const download = async () => {
    const image = props.image()
    if (!image || saving())
      return
    setSaving(true)
    try {
      const original = props.original
      const decoded = original ? null : decodeImageBytes({ url: image.src })
      const fileName = props.fileName
      if (decoded) {
        await saveBytesFile(decoded.content, imageDownloadName(decoded.mimeType, fileName), decoded.mimeType)
      }
      else {
        const blob = original ?? await renderPng(image)
        await saveBytesFile(new Uint8Array(await blob.arrayBuffer()), imageDownloadName(blob.type, fileName), blob.type)
      }
    }
    catch (error) {
      showWarnToastWithLoggedCause('Could not download the image. Try again.', error)
    }
    finally {
      setSaving(false)
    }
  }

  return (
    <>
      <IconButton
        icon={copied() ? Check : Copy}
        size="sm"
        title={copied() ? 'Copied' : 'Copy Image'}
        onClick={() => void copy()}
      />
      <Show when={!props.downloadInHeader}>
        <IconButton
          icon={Download}
          size="sm"
          title="Download Image"
          state={saving() ? IconButtonState.Loading : IconButtonState.Enabled}
          onClick={() => void download()}
        />
      </Show>
    </>
  )
}
