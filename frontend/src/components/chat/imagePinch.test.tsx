import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { testImageActions } from '~/test-support/imageActions'
import { stubBoundingRect } from '~/test-support/pointer'
import { ChatExpansion } from './ChatExpansion'
import { MarkdownHtmlBody } from './markdownHtmlSegment'
import { ImageResultView } from './results/imageResult'

const data = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='
const src = `data:image/png;base64,${data}`

function touch(image: HTMLElement, type: string, xs: number[], other?: HTMLElement) {
  const targetTouches = xs.map(clientX => ({ target: image, clientX, clientY: 50 }))
  const touches = other ? [...targetTouches, { target: other, clientX: 80, clientY: 50 }] : targetTouches
  const event = Object.assign(new Event(type, { bubbles: true, cancelable: true }), { touches, targetTouches })
  image.dispatchEvent(event)
  return event.defaultPrevented
}

function gesture(image: HTMLElement, type: string) {
  const event = new Event(type, { bubbles: true, cancelable: true })
  image.dispatchEvent(event)
  return event.defaultPrevented
}

function markdown() {
  const html = `<img alt="Preview" src="${src}"><a href="https://example.com"><img alt="Link" src="${src}"></a>`
  const view = render(() => (
    <ChatExpansion active>
      <MarkdownHtmlBody html={() => html} />
    </ChatExpansion>
  ))
  const image = screen.getByAltText('Preview')
  const link = screen.getByAltText('Link')
  stubBoundingRect(image, 200, 100)
  stubBoundingRect(link, 200, 100)
  return { image, link, unmount: view.unmount }
}

describe('opening an image with a pinch', () => {
  it('leaves a single finger, linked images and touches across two images to the browser', () => {
    const { image, link } = markdown()
    expect(touch(image, 'touchstart', [40])).toBe(false)
    expect(touch(link, 'touchstart', [30, 60])).toBe(false)
    expect(touch(image, 'touchstart', [40], link)).toBe(false)
    expect(gesture(image, 'gesturestart')).toBe(false)
    expect(touch(image, 'touchmove', [10, 100])).toBe(false)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('claims the WebKit gesture only while pinching and opens embedded Markdown once', () => {
    const { image } = markdown()
    expect(touch(image, 'touchstart', [40, 60])).toBe(true)
    expect(gesture(image, 'gesturestart')).toBe(true)
    touch(image, 'touchmove', [39, 61])
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(touch(image, 'touchmove', [30, 70])).toBe(true)
    const dialog = screen.getByRole('dialog', { name: 'Image' })
    expect(within(dialog).getByAltText('Preview')).toHaveAttribute('src', src)
    expect(gesture(image, 'gesturechange')).toBe(true)
    touch(image, 'touchmove', [10, 90])
    touch(image, 'touchend', [10])
    expect(gesture(image, 'gesturechange')).toBe(false)
    expect(screen.getByRole('dialog')).toBe(dialog)
  })

  it.each(['touchcancel', 'touchend', 'third finger', 'unmount'])('releases an unfinished pinch on %s', (reason) => {
    const { image, unmount } = markdown()
    touch(image, 'touchstart', [40, 60])
    expect(gesture(image, 'gesturestart')).toBe(true)
    if (reason === 'unmount')
      unmount()
    else if (reason === 'third finger')
      touch(image, 'touchstart', [40, 60, 80])
    else
      touch(image, reason, [])
    expect(gesture(image, 'gesturechange')).toBe(false)
    expect(touch(image, 'touchmove', [10, 90])).toBe(false)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('keeps the tool result tab action and its index when a pinch expands the image', () => {
    const openImage = vi.fn()
    render(() => (
      <ChatExpansion active>
        <ImageResultView
          source={{ data, mimeType: 'image/png', description: 'Screenshot' }}
          index={3}
          actions={testImageActions({ openImage })}
        />
      </ChatExpansion>
    ))
    const image = screen.getByAltText('Screenshot')
    stubBoundingRect(image, 200, 100)
    touch(image, 'touchstart', [50, 50])
    touch(image, 'touchmove', [10, 90])
    touch(image, 'touchend', [])
    const dialog = screen.getByRole('dialog', { name: 'Image' })
    expect(within(dialog).getByAltText('Screenshot')).toHaveAttribute('src', src)
    expect(openImage).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Open in Tab' }))
    expect(openImage).toHaveBeenCalledExactlyOnceWith({ index: 3 })
  })
})
