import { render } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { ChatDropZone } from './ChatDropZone'

interface FakeDataTransfer {
  types: string[]
  files: File[]
  dropEffect: string
}

function fakeDataTransfer(files: File[] = [
  new File(['x'], 'x.png', { type: 'image/png' }),
]): FakeDataTransfer {
  return {
    types: ['Files'],
    files,
    dropEffect: '',
  }
}

function dispatchDragEvent(target: Element, type: string, dataTransfer: FakeDataTransfer): Event {
  const event = new Event(type, { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'dataTransfer', { value: dataTransfer })
  target.dispatchEvent(event)
  return event
}

describe('ChatDropZone', () => {
  it('shows the overlay while dragging files over the zone and clears it on dragleave', () => {
    const { container, queryByText } = render(() => (
      <ChatDropZone mode="attachOrSend">
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))

    const inner = container.querySelector('[data-testid="inner"]') as HTMLElement
    dispatchDragEvent(inner, 'dragenter', fakeDataTransfer())
    expect(queryByText('Drop files to attach')).toBeTruthy()

    dispatchDragEvent(inner, 'dragleave', fakeDataTransfer())
    expect(queryByText('Drop files to attach')).toBeFalsy()
  })

  it('clears the overlay after a drop bubbles up to the zone', () => {
    const onDrop = vi.fn()
    const { container, queryByText } = render(() => (
      <ChatDropZone mode="attachOrSend" onDrop={onDrop}>
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))

    const inner = container.querySelector('[data-testid="inner"]') as HTMLElement
    dispatchDragEvent(inner, 'dragenter', fakeDataTransfer())
    expect(queryByText('Drop files to attach')).toBeTruthy()

    dispatchDragEvent(inner, 'drop', fakeDataTransfer())

    expect(queryByText('Drop files to attach')).toBeFalsy()
    expect(onDrop).toHaveBeenCalledTimes(1)
  })

  it('clears the overlay even when an inner handler stops propagation', () => {
    // Reproduces the lingering-overlay bug: MarkdownEditor installs a
    // capture-phase drop listener that calls stopPropagation() to keep
    // dropped files out of ProseMirror, which previously prevented
    // ChatDropZone's bubble-phase drop handler from ever resetting the
    // overlay state.
    const onDrop = vi.fn()
    const { container, queryByText } = render(() => (
      <ChatDropZone mode="attachOrSend" onDrop={onDrop}>
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))

    const inner = container.querySelector('[data-testid="inner"]') as HTMLElement
    inner.addEventListener('drop', (e) => {
      e.preventDefault()
      e.stopPropagation()
    }, true)

    dispatchDragEvent(inner, 'dragenter', fakeDataTransfer())
    expect(queryByText('Drop files to attach')).toBeTruthy()

    dispatchDragEvent(inner, 'drop', fakeDataTransfer())

    expect(queryByText('Drop files to attach')).toBeFalsy()
    // The inner handler consumed the drop, so the outer onDrop must not fire.
    expect(onDrop).not.toHaveBeenCalled()
  })

  it('ignores drags that do not contain files', () => {
    const { container, queryByText } = render(() => (
      <ChatDropZone mode="attachOrSend">
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))

    const inner = container.querySelector('[data-testid="inner"]') as HTMLElement
    dispatchDragEvent(inner, 'dragenter', {
      types: ['text/plain'],
      files: [],
      dropEffect: '',
    })
    expect(queryByText('Drop files to attach')).toBeFalsy()
  })

  // The browser opens a file that no element accepts, in place of LeapMux or in a new tab.
  it.each(['dragenter', 'dragover', 'drop'])('cancels a %s of a file while it refuses files, and accepts nothing', (type) => {
    const onDrop = vi.fn()
    const { getByTestId, queryByText } = render(() => (
      <ChatDropZone mode="refuse" onDrop={onDrop}>
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))
    const dataTransfer = fakeDataTransfer()
    const event = dispatchDragEvent(getByTestId('inner'), type, dataTransfer)

    expect(event.defaultPrevented).toBe(true)
    if (type === 'dragover')
      expect(dataTransfer.dropEffect).toBe('none')
    expect(queryByText('Drop files to attach')).toBeNull()
    expect(onDrop).not.toHaveBeenCalled()
  })

  it('leaves a drag without a file to the elements inside', () => {
    const { getByTestId } = render(() => (
      <ChatDropZone mode="attachOrSend">
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))
    const text = { ...fakeDataTransfer([]), types: ['text/plain'] }
    expect(dispatchDragEvent(getByTestId('inner'), 'dragover', text).defaultPrevented).toBe(false)
  })

  it.each([
    { mode: 'attachOrSend', offersShift: true },
    { mode: 'attach', offersShift: false },
  ] as const)('offers the Shift key in the mode $mode: $offersShift', ({ mode, offersShift }) => {
    const { getByTestId, queryByText } = render(() => (
      <ChatDropZone mode={mode}>
        <div data-testid="inner">child</div>
      </ChatDropZone>
    ))
    dispatchDragEvent(getByTestId('inner'), 'dragenter', fakeDataTransfer())
    expect(queryByText('Drop files to attach')).not.toBeNull()
    expect(queryByText('Hold Shift to send immediately') !== null).toBe(offersShift)
  })
})
