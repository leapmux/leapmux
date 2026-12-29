import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { KEY_DRAFT_TABS, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { settle } from '~/test-support/async'
import { createAccountSnapshotPersistence } from './accountSnapshotPersistence'

describe('createAccountSnapshotPersistence hydrated accessor', () => {
  afterEach(() => {
    resetStorageAccountForTests()
  })

  it('tracks whether the current account and generation are hydrated', async () => {
    const [generation, setGeneration] = createSignal(1)
    const [value, setValue] = createSignal('initial')
    let hydrated!: () => boolean
    const dispose = createRoot((d) => {
      hydrated = createAccountSnapshotPersistence({
        storageKey: KEY_DRAFT_TABS,
        debounceMs: 50,
        onAccountEnd: () => () => {},
        generation,
        track: () => void value(),
        hasLocalData: () => value() !== '',
        serialize: () => value(),
        deserialize: raw => (typeof raw === 'string' ? raw : ''),
        hydratePersisted: next => setValue(next),
        clearAccount: () => setValue(''),
        isEmptySnapshot: snap => snap === '',
        isEmptyDecoded: decoded => decoded === '',
      })
      return d
    })

    // No account active yet -> not hydrated.
    expect(hydrated()).toBe(false)

    // Activate account -> async load completes and marks hydrated true for (account, generation).
    setStorageAccountForTests('u-1')
    await settle()
    expect(hydrated()).toBe(true)

    // Bumping generation invalidates hydration until re-hydrated.
    setGeneration(2)
    expect(hydrated()).toBe(false)

    // Switching account re-hydrates against the new account and current generation.
    setStorageAccountForTests('u-2')
    await settle()
    expect(hydrated()).toBe(true)

    // Clearing account resets hydrated to false.
    resetStorageAccountForTests()
    expect(hydrated()).toBe(false)

    dispose()
  })
})
