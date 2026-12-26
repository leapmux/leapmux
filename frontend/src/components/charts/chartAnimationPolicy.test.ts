import { afterEach, describe, expect, it } from 'vitest'
import {
  deleteAccountData,
  resetStorageAccountForTests,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import { runTestResetHooks } from '~/lib/testResetHooks'
import { _resetChartEntranceHistoryForTest, claimChartEntrance } from './chartAnimationPolicy'

describe('chartAnimationPolicy', () => {
  afterEach(() => {
    _resetChartEntranceHistoryForTest()
    resetStorageAccountForTests()
    setStorageAccountForTests('user-a')
    runTestResetHooks('afterStorageAccount')
  })

  it('returns false in premeasureMode without consuming the session key', () => {
    expect(claimChartEntrance('w1:m1:c1', { premeasureMode: true })).toBe(false)
    expect(claimChartEntrance('w1:m1:c1', { premeasureMode: false })).toBe(true)
    expect(claimChartEntrance('w1:m1:c1')).toBe(false)
  })

  it('returns true unconditionally when sessionKey is undefined', () => {
    expect(claimChartEntrance(undefined)).toBe(true)
    expect(claimChartEntrance(undefined)).toBe(true)
    expect(claimChartEntrance(undefined, { premeasureMode: true })).toBe(false)
  })

  it('claims a key once per session and evicts the oldest key past 1024 entries', () => {
    for (let i = 0; i < 1024; i++)
      expect(claimChartEntrance(`key-${i}`)).toBe(true)

    // Still tracked -> false (and refreshes key-1 as recently seen)
    expect(claimChartEntrance('key-1')).toBe(false)
    // Adding key-1024 evicts oldest entry (`key-0`), keeping `key-1`
    expect(claimChartEntrance('key-1024')).toBe(true)
    expect(claimChartEntrance('key-1')).toBe(false)
    expect(claimChartEntrance('key-0')).toBe(true)
  })

  it('clears history on account switch, account deletion, and stays subscribed after test reset hooks', async () => {
    setStorageAccountForTests('user-a')
    runTestResetHooks('afterStorageAccount')

    // Account switch clears history
    expect(claimChartEntrance('chart-switch')).toBe(true)
    expect(claimChartEntrance('chart-switch')).toBe(false)
    setStorageAccountForTests('user-b')
    expect(claimChartEntrance('chart-switch')).toBe(true)

    // Account data deletion clears history
    expect(claimChartEntrance('chart-delete')).toBe(true)
    expect(claimChartEntrance('chart-delete')).toBe(false)
    const activeAccount = storageAccountId()
    expect(activeAccount).not.toBeNull()
    await deleteAccountData(activeAccount!)
    expect(claimChartEntrance('chart-delete')).toBe(true)

    // Re-subscribes idempotently after resetStorageAccountForTests + runTestResetHooks
    resetStorageAccountForTests()
    setStorageAccountForTests('user-c')
    runTestResetHooks('afterStorageAccount')
    runTestResetHooks('afterStorageAccount')
    expect(claimChartEntrance('chart-after-reset')).toBe(true)
    expect(claimChartEntrance('chart-after-reset')).toBe(false)
    setStorageAccountForTests('user-d')
    expect(claimChartEntrance('chart-after-reset')).toBe(true)
  })
})
