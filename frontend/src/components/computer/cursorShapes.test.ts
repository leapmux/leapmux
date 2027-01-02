import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { MediaCursorUpdateSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { createCursorShapes } from './cursorShapes'

function update(cursorId: string, image = true) {
  return create(MediaCursorUpdateSchema, {
    visible: true,
    cursorId,
    ...(image ? { width: 2, height: 1, hotspotX: 1, rgba: new Uint8Array(8).fill(cursorId.length), imageScale: 2 } : {}),
  })
}

describe('createCursorShapes', () => {
  it('remembers a shape whose later updates give only its ID', () => {
    const shapeFor = createCursorShapes()
    const beam = shapeFor(update('beam'))
    expect(beam).toMatchObject({ width: 2, height: 1, hotspotX: 1, scale: 2 })
    shapeFor(update('hand'))
    expect(shapeFor(update('beam', false))).toBe(beam)
  })

  it('knows no shape for an ID without an image, and for an image of the wrong size', () => {
    const shapeFor = createCursorShapes()
    expect(shapeFor(update('unknown', false))).toBeUndefined()
    const broken = update('broken')
    broken.rgba = new Uint8Array(7)
    expect(shapeFor(broken)).toBeUndefined()
  })

  it('reads an absent scale as one', () => {
    const plain = update('plain')
    plain.imageScale = 0
    expect(createCursorShapes()(plain)?.scale).toBe(1)
  })

  it('forgets the shape that the desktop used least recently', () => {
    const shapeFor = createCursorShapes()
    shapeFor(update('first'))
    shapeFor(update('second'))
    for (let i = 0; i < 63; i++) {
      shapeFor(update(`animated-${i}`))
      shapeFor(update('first', false))
    }
    expect(shapeFor(update('first', false))).toBeDefined()
    expect(shapeFor(update('second', false))).toBeUndefined()
  })
})
