import { vi } from 'vitest'

const LINE_PX = 18

/** The class that has the property of an element. The two test DOMs put it into different ones. */
function ownerOf(name: string): object {
  let owner: object = HTMLElement.prototype
  while (!Object.hasOwn(owner, name))
    owner = Object.getPrototypeOf(owner) as object
  return owner
}

/**
 * Give the boxes of the queue a size, because the test DOM measures every box as 0. `linesOf` says how many lines the
 * text of a box takes, and a box shows at most three of them. `cutOf` says by how many pixels the level below the title is
 * too long for its place. `undefined` keeps the box or the level without a size.
 * `vi.restoreAllMocks()` ends it.
 */
export function stubAttentionBoxes(linesOf: (text: string) => number | undefined, cutOf: (text: string) => number | undefined = () => 0): void {
  const isLevel = (node: Node) => node instanceof Element
    && (node.getAttribute('data-testid') === 'needs-attention-place' || node.getAttribute('data-testid') === 'needs-attention-reason')
  const sizes = {
    clientWidth: () => 225,
    scrollWidth: () => 225,
    clientHeight: (lines: number) => Math.min(lines, 3) * LINE_PX,
    scrollHeight: (lines: number) => lines * LINE_PX,
  }
  for (const [name, size] of Object.entries(sizes) as [keyof typeof sizes, (lines: number) => number][]) {
    vi.spyOn(ownerOf(name) as Element, name, 'get').mockImplementation(function (this: Element) {
      const text = this.textContent ?? ''
      const lines = this.getAttribute('data-testid') === 'needs-attention-subject'
        ? linesOf(text)
        : isLevel(this) && cutOf(text) !== undefined
          ? 1
          : undefined
      return lines === undefined
        ? 0
        : size(lines)
    })
  }
  // An element of the test DOM has no width of its own, so the width of its text is the part that is too long.
  vi.spyOn(Range.prototype, 'getBoundingClientRect').mockImplementation(function (this: Range) {
    const { startContainer } = this
    return new DOMRect(0, 0, isLevel(startContainer)
      ? cutOf(startContainer.textContent ?? '')
      : 0, LINE_PX)
  })
}
