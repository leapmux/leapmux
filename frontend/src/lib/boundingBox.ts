/** The smallest rectangle around all `rects`. Undefined without one. */
export function boundingBox(rects: readonly { left: number, top: number, right: number, bottom: number }[]): DOMRect | undefined {
  if (rects.length === 0)
    return undefined
  const left = Math.min(...rects.map(rect => rect.left))
  const top = Math.min(...rects.map(rect => rect.top))
  return new DOMRect(left, top, Math.max(...rects.map(rect => rect.right)) - left, Math.max(...rects.map(rect => rect.bottom)) - top)
}
