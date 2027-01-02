import { describe, expect, it } from 'vitest'
import { boundingBox } from './boundingBox'

describe('boundingBox', () => {
  it('holds every rectangle, also when the last one is not the lowest', () => {
    expect(boundingBox([new DOMRect(50, 10, 100, 20), new DOMRect(0, 30, 80, 20), new DOMRect(20, 0, 10, 10)]))
      .toMatchObject({ left: 0, top: 0, right: 150, bottom: 50 })
  })

  it('is absent without a rectangle', () => {
    expect(boundingBox([])).toBeUndefined()
  })
})
