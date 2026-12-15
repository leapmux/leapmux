import type { SettingValue } from '~/generated/proto/leapmux/v1/settings_pb'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStateDomain } from '~/generated/proto/leapmux/v1/user_sync_pb'
import {
  resetBrowserStorageForTests,
  resetStorageAccountForTests,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import { clearAccountStateBusForTest, emitAccountStateChanged } from '~/lib/sync/accountStateBus'

import { createAdminSettingsStore } from './adminSettings.store'

const listSettings = vi.hoisted(() => vi.fn())
const updateSettings = vi.hoisted(() => vi.fn())
const resetSettings = vi.hoisted(() => vi.fn())
const loadSystemInfo = vi.hoisted(() => vi.fn(() => Promise.resolve()))

vi.mock('~/api/clients', () => ({
  adminSettingsClient: {
    listSettings,
    updateSettings,
    resetSettings,
  },
}))

vi.mock('~/lib/systemInfo', () => ({ loadSystemInfo }))

function value(key: string, effectiveJson: string, customized = false): SettingValue {
  return {
    key,
    valueJson: effectiveJson,
    effectiveJson,
    customized,
    secretSet: {},
  } as unknown as SettingValue
}

describe('createAdminSettingsStore', () => {
  it('is restricted by the admin accessor: load is a no-op and mutations refuse', async () => {
    const store = createAdminSettingsStore(() => false)
    await store.load()
    expect(listSettings).not.toHaveBeenCalled()
    await expect(store.update('signup_enabled', 'true')).rejects.toThrow(/administrator/)
    await expect(store.updateSecret('smtp', '{"password":"x"}')).rejects.toThrow(/administrator/)
    await expect(store.reset('signup_enabled')).rejects.toThrow(/administrator/)
  })

  it('loads descriptors and values when enabled', async () => {
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'session_duration_seconds',
          category: 'general',
          title: 'Session duration',
          summary: '',
          order: 30,
          hiddenInSolo: false,
          restart: false,
          fields: [],
        },
      ],
      values: [
        value('session_duration_seconds', '604800'),
      ],
    })
    const store = createAdminSettingsStore(() => true)
    await store.load()
    expect(store.state.descriptors).toHaveLength(1)
    expect(store.values().get('session_duration_seconds')?.effectiveJson).toBe('604800')
    expect(store.state.error).toBeNull()
  })

  it('records load errors on the store', async () => {
    listSettings.mockRejectedValue(new Error('forbidden'))
    const store = createAdminSettingsStore(() => true)
    await store.load()
    expect(store.state.error).toBe('forbidden')
  })

  it('a stale response never overwrites a newer one', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    listSettings.mockImplementationOnce(() => new Promise(resolve => (resolveFirst = resolve)))
    listSettings.mockResolvedValueOnce({
      descriptors: [],
      values: [
        value('smtp', '{"host":"a"}'),
      ],
    })
    const store = createAdminSettingsStore(() => true)
    const first = store.load()
    const second = store.load()
    await second
    resolveFirst({
      descriptors: [],
      values: [
        value('smtp', '{"host":"stale"}'),
      ],
    })
    await first
    expect(store.values().get('smtp')?.effectiveJson).toBe('{"host":"a"}')
  })

  it('merges write replies (public, secret, reset) and records rejections without applying', async () => {
    const store = createAdminSettingsStore(() => true)
    updateSettings.mockResolvedValue({
      values: [
        value('session_duration_seconds', '3600', true),
      ],
    })
    await store.update('session_duration_seconds', '3600')
    expect(updateSettings).toHaveBeenLastCalledWith({
      writes: [
        { key: 'session_duration_seconds', partialJson: '3600' },
      ],
    })
    expect(store.values().get('session_duration_seconds')?.effectiveJson).toBe('3600')

    // The reply must be MERGED, exactly as update and reset are: the store
    // returns the one value from the RPC so the row re-renders with the server's
    // truth (a secret's `secretSet` flips to true). Asserting only the call
    // argument would still pass if the reply were dropped.
    updateSettings.mockResolvedValue({
      values: [
        value('smtp', '{"host":"mail"}', true),
      ],
    })
    await store.updateSecret('smtp', '{"password":"hunter2"}')
    expect(updateSettings).toHaveBeenLastCalledWith({
      writes: [
        { key: 'smtp', secretPartialJson: '{"password":"hunter2"}' },
      ],
    })
    expect(store.values().get('smtp')?.effectiveJson).toBe('{"host":"mail"}')
    expect(store.state.writeError).toBeNull()

    // And a refused secret write records the error against its own key
    // without disturbing the stored value, like the other two mutators.
    updateSettings.mockRejectedValue(new Error('keystore unavailable'))
    await expect(store.updateSecret('smtp', '{"password":"x"}')).rejects.toThrow('keystore unavailable')
    expect(store.values().get('smtp')?.effectiveJson).toBe('{"host":"mail"}')
    expect(store.state.writeError).toMatchObject({ key: 'smtp' })
    updateSettings.mockReset()

    updateSettings.mockRejectedValue(new Error('validation failed'))
    await expect(store.update('session_duration_seconds', '1')).rejects.toThrow('validation failed')
    expect(store.values().get('session_duration_seconds')?.effectiveJson).toBe('3600')
    expect(store.state.writeError).toMatchObject({ key: 'session_duration_seconds' })

    resetSettings.mockResolvedValue({
      values: [
        value('session_duration_seconds', '604800', false),
      ],
    })
    await store.reset('session_duration_seconds')
    expect(resetSettings).toHaveBeenLastCalledWith({
      keys: ['session_duration_seconds'],
    })
    expect(store.values().get('session_duration_seconds')?.effectiveJson).toBe('604800')

    resetSettings.mockRejectedValue(new Error('reset refused'))
    await expect(store.reset('session_duration_seconds')).rejects.toThrow('reset refused')
    expect(store.values().get('session_duration_seconds')?.effectiveJson).toBe('604800')
    expect(store.state.writeError).toMatchObject({ key: 'session_duration_seconds', message: 'reset refused' })
  })

  it('clears its contents when the session loses admin', async () => {
    const [enabled, setEnabled] = createSignal(true)
    listSettings.mockResolvedValue({
      descriptors: [
        {
          key: 'smtp',
          category: 'email',
          title: 'SMTP relay',
          summary: '',
          order: 10,
          hiddenInSolo: false,
          restart: false,
          fields: [],
        },
      ],
      values: [
        value('smtp', '{}'),
      ],
    })
    const store = createAdminSettingsStore(enabled)
    await store.load()
    expect(store.state.descriptors).toHaveLength(1)
    setEnabled(false)
    await store.load()
    expect(store.state.descriptors).toHaveLength(0)
    expect(store.values().size).toBe(0)
  })
})

/**
 * Half of what GetSystemInfo answers IS hub settings, and the page fetches it
 * once at bootstrap. Without a refresh here every one of those flags stayed
 * at the value the page loaded with: an administrator who published the hub's
 * URL watched Add passkey stay disabled, on the screen that just accepted
 * the change, with no way to know why.
 */
// The hub's write and reset verbs answer one value per listed key. A reply
// that lists none leaves the stored value as it was, and records no error.
describe('createAdminSettingsStore with a reply that lists no value', () => {
  beforeEach(() => {
    updateSettings.mockReset()
    resetSettings.mockReset()
  })

  it('keeps the stored value for each of the three verbs', async () => {
    listSettings.mockResolvedValue({
      descriptors: [],
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })
    const store = createAdminSettingsStore(() => true)
    await store.load()
    updateSettings.mockResolvedValue({ values: [] })
    resetSettings.mockResolvedValue({ values: [] })

    await store.update('public_url', '"https://other.example"')
    await store.updateSecret('public_url', '{"token":"x"}')
    await store.reset('public_url')

    expect(store.values().get('public_url')?.effectiveJson).toBe('"https://hub.example"')
    expect(store.state.writeError).toBeNull()
  })
})

describe('createAdminSettingsStore system-info convergence', () => {
  beforeEach(() => {
    loadSystemInfo.mockReset().mockResolvedValue(undefined)
    updateSettings.mockReset()
    resetSettings.mockReset()
  })

  it('re-reads the system info after each accepted write', async () => {
    const store = createAdminSettingsStore(() => true)

    updateSettings.mockResolvedValue({
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })
    await store.update('public_url', '"https://hub.example"')
    expect(loadSystemInfo).toHaveBeenCalledWith(true)

    updateSettings.mockResolvedValue({
      values: [
        value('smtp', '{"host":"mail"}', true),
      ],
    })
    await store.updateSecret('smtp', '{"password":"hunter2"}')
    expect(loadSystemInfo).toHaveBeenCalledTimes(2)

    resetSettings.mockResolvedValue({
      values: [
        value('public_url', '""', false),
      ],
    })
    await store.reset('public_url')
    expect(loadSystemInfo).toHaveBeenCalledTimes(3)
  })

  // A refused write changed nothing on the hub, so there is nothing to
  // converge on and the round trip is waste. Both refusals count: one the hub
  // raised, and one the store's own admin guard raised before it asked.
  it('does not re-read after a refused write', async () => {
    const store = createAdminSettingsStore(() => true)
    updateSettings.mockRejectedValue(new Error('validation failed'))

    await expect(store.update('public_url', '"nonsense"')).rejects.toThrow('validation failed')
    expect(updateSettings).toHaveBeenCalledTimes(1)
    expect(loadSystemInfo).not.toHaveBeenCalled()
  })

  it('does not re-read for a write the admin guard refused', async () => {
    const store = createAdminSettingsStore(() => false)

    await expect(store.update('public_url', '"https://hub.example"')).rejects.toThrow(/administrator/)
    expect(updateSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()
  })

  // The row must not wait on a second round trip to show the value the hub
  // already accepted. A refresh that never settles must not hold the reply.
  it('merges the reply without waiting for the refresh', async () => {
    const store = createAdminSettingsStore(() => true)
    loadSystemInfo.mockReturnValue(new Promise(() => {}))
    updateSettings.mockResolvedValue({
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })

    await store.update('public_url', '"https://hub.example"')
    expect(store.values().get('public_url')?.effectiveJson).toBe('"https://hub.example"')
  })

  // A failed refresh keeps the previous snapshot. It must not turn an
  // accepted write into a reported failure, and it must not reach the console
  // as an unhandled rejection.
  it('keeps an accepted write accepted when the refresh fails', async () => {
    const store = createAdminSettingsStore(() => true)
    loadSystemInfo.mockRejectedValue(new Error('hub unreachable'))
    updateSettings.mockResolvedValue({
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })

    await store.update('public_url', '"https://hub.example"')
    expect(store.state.writeError).toBeNull()
    expect(store.values().get('public_url')?.effectiveJson).toBe('"https://hub.example"')
  })
})

describe('createAdminSettingsStore AccountStateChanged subscription', () => {
  beforeEach(() => {
    listSettings.mockReset()
    loadSystemInfo.mockReset().mockResolvedValue(undefined)
    clearAccountStateBusForTest()
    resetBrowserStorageForTests()
    setStorageAccountForTests('admin-user-1')
  })

  afterEach(() => {
    clearAccountStateBusForTest()
    resetBrowserStorageForTests()
  })

  it('refetches admin settings and refreshes system info on ADMIN_SETTINGS while mounted and loaded', async () => {
    listSettings
      .mockResolvedValueOnce({
        descriptors: [],
        values: [
          value('public_url', '"https://old.example"', true),
        ],
      })
      .mockResolvedValueOnce({
        descriptors: [],
        values: [
          value('public_url', '"https://new.example"', true),
        ],
      })

    await createRoot(async (dispose) => {
      try {
        const store = createAdminSettingsStore(() => true)
        await store.load()
        expect(listSettings).toHaveBeenCalledTimes(1)
        expect(loadSystemInfo).not.toHaveBeenCalled()

        emitAccountStateChanged({
          accountKey: storageAccountId()!,
          domain: AccountStateDomain.ADMIN_SETTINGS,
        })
        await Promise.resolve()
        await Promise.resolve()

        expect(listSettings).toHaveBeenCalledTimes(2)
        expect(loadSystemInfo).toHaveBeenCalledExactlyOnceWith(true)
        expect(store.values().get('public_url')?.effectiveJson).toBe('"https://new.example"')
      }
      finally {
        dispose()
      }
    })
  })

  it('does not refetch before load, when disabled, for other accounts or domains, or after dispose', async () => {
    listSettings.mockResolvedValue({
      descriptors: [],
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })

    const [enabled, setEnabled] = createSignal(true)
    const { store, dispose } = createRoot(disposeRoot => ({
      store: createAdminSettingsStore(enabled),
      dispose: disposeRoot,
    }))

    const accountKey = storageAccountId()!

    // Before load: !store.state.loaded prevents refetch.
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.ADMIN_SETTINGS })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()

    await store.load()
    listSettings.mockClear()
    loadSystemInfo.mockClear()

    // Other domains are ignored.
    for (const domain of [AccountStateDomain.PROFILE, AccountStateDomain.CREDENTIALS, AccountStateDomain.APPS])
      emitAccountStateChanged({ accountKey, domain })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()

    // Another accountKey is ignored.
    emitAccountStateChanged({ accountKey: `${accountKey}:other`, domain: AccountStateDomain.ADMIN_SETTINGS })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()

    // Unset storage account is ignored.
    resetStorageAccountForTests()
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.ADMIN_SETTINGS })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()
    setStorageAccountForTests('admin-user-1')

    // Disabled (!enabled()) prevents refetch.
    setEnabled(false)
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.ADMIN_SETTINGS })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()

    // Re-enable, then dispose (unmount) — events after disposal must not refetch.
    setEnabled(true)
    dispose()
    emitAccountStateChanged({ accountKey, domain: AccountStateDomain.ADMIN_SETTINGS })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()
  })

  it('does not subscribe when created outside a reactive owner and tolerates system-info failure on refetch', async () => {
    listSettings.mockResolvedValue({
      descriptors: [],
      values: [
        value('public_url', '"https://hub.example"', true),
      ],
    })

    // Created outside createRoot (getOwner() === null).
    const unowned = createAdminSettingsStore(() => true)
    await unowned.load()
    listSettings.mockClear()
    emitAccountStateChanged({
      accountKey: storageAccountId()!,
      domain: AccountStateDomain.ADMIN_SETTINGS,
    })
    await Promise.resolve()
    expect(listSettings).not.toHaveBeenCalled()
    expect(loadSystemInfo).not.toHaveBeenCalled()

    // Inside owner: rejected loadSystemInfo(true) is swallowed without unhandled rejection.
    loadSystemInfo.mockRejectedValueOnce(new Error('hub unreachable'))
    await createRoot(async (dispose) => {
      try {
        const owned = createAdminSettingsStore(() => true)
        await owned.load()
        listSettings.mockClear()

        emitAccountStateChanged({
          accountKey: storageAccountId()!,
          domain: AccountStateDomain.ADMIN_SETTINGS,
        })
        await Promise.resolve()
        await Promise.resolve()

        expect(listSettings).toHaveBeenCalledTimes(1)
        expect(loadSystemInfo).toHaveBeenCalledExactlyOnceWith(true)
      }
      finally {
        dispose()
      }
    })
  })
})
