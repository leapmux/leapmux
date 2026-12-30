import { render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { stubAttentionBoxes } from '~/test-support/attentionBox'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { AttentionText } from './AttentionText'

describe('AttentionText', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    const inert = globalThis.ResizeObserver
    installControllableResizeObserver()
    onTestFinished(() => {
      globalThis.ResizeObserver = inert
    })
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  const box = () => screen.getByTestId('needs-attention-subject')
  const resize = async (element: Element) => {
    triggerResizeObserverForSync(element)
    await vi.advanceTimersByTimeAsync(40)
  }

  function open(linesOf: (text: string) => number | undefined, first = 'one', cutOf?: (text: string) => number | undefined) {
    stubAttentionBoxes(linesOf, cutOf)
    const [text, setText] = createSignal(first)
    const [place, setPlace] = createSignal<HTMLElement>()
    const onFits = vi.fn()
    render(() => (
      <>
        <span ref={setPlace} data-testid="needs-attention-place">{text()}</span>
        <AttentionText
          text={text()}
          tooltip={text()}
          place={cutOf && place()}
          onFits={onFits}
        >
          {text()}
        </AttentionText>
      </>
    ))
    return { onFits, setText, place }
  }

  it.each([[1, true], [3, true], [4, false], [40, false], [undefined, undefined]])('says for %s lines whether the whole text shows: %s', (lines, fits) => {
    expect(open(() => lines).onFits).toHaveBeenLastCalledWith(fits)
  })

  it('counts a line that is cut in its width', () => {
    const { onFits, setText } = open(() => 1)
    vi.spyOn(box(), 'scrollWidth', 'get').mockReturnValue(400)
    setText('a long word without a space')
    expect(onFits).toHaveBeenLastCalledWith(false)
  })

  it.each<[string, (text: string) => number | undefined, boolean | undefined]>([
    ['shows', () => 0, true],
    // The browser rounds a size to whole pixels, and the line ends with "…" already.
    ['is too long by a part of a pixel', text => text === 'one' ? 0.4 : 0, false],
    ['is cut', () => 32, false],
    ['has no size yet', () => undefined, undefined],
  ])('counts the level above the box, which %s', (_, cutOf, fits) => {
    expect(open(() => 1, 'one', cutOf).onFits).toHaveBeenLastCalledWith(fits)
    expect(open(() => 4, 'one', cutOf).onFits).toHaveBeenLastCalledWith(fits && false)
  })

  it('measures the level above again after a change of the text, of the width, and of the font', async () => {
    let cut = 0
    const { onFits, setText, place } = open(() => 1, 'one', text => text === 'a longer name' ? 32 : cut)
    expect(onFits).toHaveBeenLastCalledWith(true)
    setText('a longer name')
    expect(onFits).toHaveBeenLastCalledWith(false)
    setText('one')
    expect(onFits).toHaveBeenLastCalledWith(true)
    for (const changed of [place()!, box().closest('div:has(> [aria-hidden])')!.querySelector('[aria-hidden]')!]) {
      cut = 32
      await resize(changed)
      expect(onFits).toHaveBeenLastCalledWith(false)
      cut = 0
      await resize(changed)
      expect(onFits).toHaveBeenLastCalledWith(true)
    }
  })

  it('measures again after a change of the text', () => {
    const { onFits, setText } = open(text => text === 'one' ? 1 : 9)
    expect(onFits).toHaveBeenLastCalledWith(true)
    setText('a text that is longer')
    expect(onFits).toHaveBeenLastCalledWith(false)
  })

  it('measures again after a change of the width, and of the font in a box that keeps its size', async () => {
    let lines = 3
    const { onFits } = open(() => lines)
    lines = 4
    await resize(box())
    expect(onFits).toHaveBeenLastCalledWith(false)
    lines = 2
    const probe = box().closest('div:has(> [aria-hidden])')!.querySelector('[aria-hidden]')!
    await resize(probe)
    expect(onFits).toHaveBeenLastCalledWith(true)
  })
})
