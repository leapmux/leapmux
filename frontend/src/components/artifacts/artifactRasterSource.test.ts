import { describe, expect, it } from 'vitest'
import { repeatedGif } from '~/test-support/gifFixture'
import { animatedPng, chars } from '~/test-support/imageBytes'
import { inspectArtifactRaster } from './artifactRasterSource'

function animatedWebp(frames: number) {
  const bytes = new Uint8Array(30 + frames * 24)
  bytes.set(chars('RIFF'))
  bytes.set(chars('WEBPVP8X'), 8)
  const view = new DataView(bytes.buffer)
  view.setUint32(4, bytes.length - 8, true)
  view.setUint32(16, 10, true)
  bytes[20] = 2
  for (let offset = 30; offset < bytes.length; offset += 24) {
    bytes.set(chars('ANMF'), offset)
    view.setUint32(offset + 4, 16, true)
  }
  return bytes
}

describe('inspectArtifactRaster', () => {
  it('accepts a valid animation header above the previous cumulative pixel limit', () => {
    const bytes = repeatedGif(4096, 4096, 3)
    expect(inspectArtifactRaster(bytes)).toMatchObject({ animated: true, canPlay: true })
    expect(inspectArtifactRaster(bytes.slice(0, -1))?.canPlay).toBe(false)
    expect(inspectArtifactRaster(repeatedGif(4097, 4096, 3))).toBeUndefined()
    const long = repeatedGif(1, 1, 160)
    expect(inspectArtifactRaster(long)?.canPlay).toBe(true)
    expect(inspectArtifactRaster(long.slice(0, -1))?.canPlay).toBe(false)
  })

  it('checks APNG and WebP frame structure beyond 120 frames', () => {
    for (const bytes of [
      animatedPng(321),
      animatedWebp(321),
    ]) {
      expect(inspectArtifactRaster(bytes)).toMatchObject({ animated: true, canPlay: true })
      expect(inspectArtifactRaster(bytes.slice(0, -1))?.canPlay).toBe(false)
    }
    expect(inspectArtifactRaster(animatedPng(121, 122))?.canPlay).toBe(false)
    const broken = animatedWebp(321)
    broken[broken.length - 20] = 15
    expect(inspectArtifactRaster(broken)?.canPlay).toBe(false)
  })
})
