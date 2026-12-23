import { afterEach, describe, expect, it, vi } from 'vitest'
import * as platformBridge from '~/api/platformBridge'
import { canSeeThroughWindow, holdPageSeeThrough, SEE_THROUGH_ATTRIBUTE } from './seeThroughWindow'

const pageIsOpen = () => document.documentElement.hasAttribute(SEE_THROUGH_ATTRIBUTE)

describe('holdPageSeeThrough', () => {
  it('opens the page background until the last holder lets go', () => {
    expect(pageIsOpen()).toBe(false)
    const first = holdPageSeeThrough()
    const second = holdPageSeeThrough()
    expect(pageIsOpen()).toBe(true)
    first()
    expect(pageIsOpen()).toBe(true)
    second()
    expect(pageIsOpen()).toBe(false)
  })

  it('counts a repeated release once, so it cannot close the background under another holder', () => {
    const first = holdPageSeeThrough()
    const second = holdPageSeeThrough()
    first()
    first()
    expect(pageIsOpen()).toBe(true)
    second()
    expect(pageIsOpen()).toBe(false)
  })
})

describe('canSeeThroughWindow', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('is false in a web browser', () => {
    expect(canSeeThroughWindow()).toBe(false)
  })

  it.each([true, false])('follows what the desktop shell reports: %s', (seeThroughWindow) => {
    const web = platformBridge.getCapabilities()
    vi.spyOn(platformBridge, 'getCapabilities').mockReturnValue({ ...web, seeThroughWindow })
    expect(canSeeThroughWindow()).toBe(seeThroughWindow)
  })
})
