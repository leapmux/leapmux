import { describe, expect, it } from 'vitest'
import { localStorageLoad, localStorageStore, PREFIX_EDITOR_MIN_HEIGHT } from '~/lib/browserStorage'
import { useTestStorage } from '~/test-support/persistentStorage'
import {
  clampEditorHeight,
  clearEditorMinHeight,
  editorMinHeightKey,
  getStoredEditorMinHeight,
  persistEditorMinHeight,
} from './editorMinHeight'

// The per-agent minimum height is on the ASYNCHRONOUS storage tier, so these
// round-trips need a database to round-trip through.
useTestStorage()

const AGENT = 'agent-xyz'
const SINGLE_LINE = 32

/**
 * The stored value, as text, or null when nothing is stored.
 *
 * Through the gateway rather than by poking the store: the value lives in
 * IndexedDB under a composed key, and restating that layout here is what goes
 * stale the moment it changes.
 */
async function readStored(agentId: string): Promise<string | null> {
  const stored = await localStorageLoad<number>(`${PREFIX_EDITOR_MIN_HEIGHT}${agentId}`)
  return stored === undefined
    ? null
    : String(stored)
}

describe('editorMinHeightKey', () => {
  it('builds a per-agent key under the editor-min-height prefix', async () => {
    expect(editorMinHeightKey('agent-1')).toBe(`${PREFIX_EDITOR_MIN_HEIGHT}agent-1`)
  })
})

describe('clampEditorHeight', () => {
  it('returns the minimum when raw value is below it (drag past minimum)', async () => {
    expect(clampEditorHeight(0, 200, SINGLE_LINE)).toBe(SINGLE_LINE)
    expect(clampEditorHeight(-100, 200, SINGLE_LINE)).toBe(SINGLE_LINE)
    expect(clampEditorHeight(SINGLE_LINE - 1, 200, SINGLE_LINE)).toBe(SINGLE_LINE)
  })

  it('uses the one-line height of the current font even at a fractional scale', () => {
    expect(clampEditorHeight(30, 200, 31.5)).toBe(31.5)
    expect(clampEditorHeight(30, 200, 28)).toBe(30)
  })

  it('returns the maximum when raw value is above it (drag past maximum)', async () => {
    expect(clampEditorHeight(500, 200, SINGLE_LINE)).toBe(200)
    expect(clampEditorHeight(Number.POSITIVE_INFINITY, 540, SINGLE_LINE)).toBe(540)
  })

  it('keeps the requested height between the limits', async () => {
    expect(clampEditorHeight(100, 200, SINGLE_LINE)).toBe(100)
    expect(clampEditorHeight(SINGLE_LINE, 200, SINGLE_LINE)).toBe(SINGLE_LINE)
    expect(clampEditorHeight(200, 200, SINGLE_LINE)).toBe(200)
  })

  it('clamps to minimum when min would exceed max (degenerate constraints)', async () => {
    expect(clampEditorHeight(50, 10, SINGLE_LINE)).toBe(SINGLE_LINE)
  })
})

describe('getStoredEditorMinHeight', () => {
  it('returns undefined when no value is stored', async () => {
    expect(await getStoredEditorMinHeight(AGENT, SINGLE_LINE)).toBeUndefined()
  })

  it('round-trips a value persisted via persistEditorMinHeight', async () => {
    persistEditorMinHeight(AGENT, 100, SINGLE_LINE)
    expect(await getStoredEditorMinHeight(AGENT, SINGLE_LINE)).toBe(100)
  })

  it('returns undefined when the stored value is below the minimum (corrupt data)', async () => {
    // A stale write below MIN, stored through the gateway so it carries the
    // real key and expiry. The reader rejects it.
    localStorageStore(`${PREFIX_EDITOR_MIN_HEIGHT}${AGENT}`, 20)
    expect(await getStoredEditorMinHeight(AGENT, SINGLE_LINE)).toBeUndefined()
  })
})

describe('persistEditorMinHeight', () => {
  it('persists a value strictly greater than the minimum', async () => {
    persistEditorMinHeight(AGENT, SINGLE_LINE + 1, SINGLE_LINE)
    expect(await readStored(AGENT)).toBe(String(SINGLE_LINE + 1))
  })

  it('persists larger drag values', async () => {
    persistEditorMinHeight(AGENT, 200, SINGLE_LINE)
    expect(await readStored(AGENT)).toBe('200')
  })

  it('removes the key when the value equals the minimum (drag-back-to-min)', async () => {
    persistEditorMinHeight(AGENT, 200, SINGLE_LINE)
    expect(await readStored(AGENT)).toBe('200')
    persistEditorMinHeight(AGENT, SINGLE_LINE, SINGLE_LINE)
    expect(await readStored(AGENT)).toBeNull()
  })

  it('removes the key when the value is below the minimum', async () => {
    persistEditorMinHeight(AGENT, 200, SINGLE_LINE)
    persistEditorMinHeight(AGENT, 10, SINGLE_LINE)
    expect(await readStored(AGENT)).toBeNull()
  })

  it('removes the key when the value is undefined', async () => {
    persistEditorMinHeight(AGENT, 200, SINGLE_LINE)
    persistEditorMinHeight(AGENT, undefined, SINGLE_LINE)
    expect(await readStored(AGENT)).toBeNull()
  })

  it('does not write a key when persisting undefined into a clean state', async () => {
    persistEditorMinHeight(AGENT, undefined, SINGLE_LINE)
    expect(await readStored(AGENT)).toBeNull()
  })
})

describe('clearEditorMinHeight', () => {
  it('removes any persisted override', async () => {
    persistEditorMinHeight(AGENT, 200, SINGLE_LINE)
    expect(await readStored(AGENT)).toBe('200')
    clearEditorMinHeight(AGENT)
    expect(await readStored(AGENT)).toBeNull()
  })

  it('is a no-op when no override exists', async () => {
    expect(() => clearEditorMinHeight(AGENT)).not.toThrow()
    expect(await readStored(AGENT)).toBeNull()
  })
})

describe('persistence isolation across agents', () => {
  it('per-agent keys do not collide', async () => {
    persistEditorMinHeight('agent-a', 100, SINGLE_LINE)
    persistEditorMinHeight('agent-b', 200, SINGLE_LINE)
    expect(await getStoredEditorMinHeight('agent-a', SINGLE_LINE)).toBe(100)
    expect(await getStoredEditorMinHeight('agent-b', SINGLE_LINE)).toBe(200)

    clearEditorMinHeight('agent-a')
    expect(await getStoredEditorMinHeight('agent-a', SINGLE_LINE)).toBeUndefined()
    expect(await getStoredEditorMinHeight('agent-b', SINGLE_LINE)).toBe(200)
  })
})
