import { triggerResizeObserverFor } from '~/test-support/resizeObserverStub'

export interface ElementBoxOptions {
  width?: number
  height?: number
  top?: number
  scrollHeight?: number
}

/** Stub layout box properties and bounding rect on an element for ToC geometry tests. */
export function stubElementBox(el: HTMLElement, opts: ElementBoxOptions = {}): void {
  const width = opts.width ?? 700
  const height = opts.height ?? 900
  const top = opts.top ?? 0
  Object.defineProperty(el, 'offsetHeight', { value: height, configurable: true })
  Object.defineProperty(el, 'clientHeight', { value: height, configurable: true })
  Object.defineProperty(el, 'clientWidth', { value: width, configurable: true })
  if (opts.scrollHeight !== undefined)
    Object.defineProperty(el, 'scrollHeight', { value: opts.scrollHeight, configurable: true })
  el.getBoundingClientRect = () => new DOMRect(0, top, width, height)
  el.getClientRects = () => [new DOMRect(0, top, width, height)] as unknown as DOMRectList
}

/** Stub an element's layout box and notify any controllable ResizeObserver watching it. */
export async function stubElementBoxAndResize(el: HTMLElement, opts: ElementBoxOptions = {}): Promise<void> {
  stubElementBox(el, opts)
  await triggerResizeObserverFor(el)
}
