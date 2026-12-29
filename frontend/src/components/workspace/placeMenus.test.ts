import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { offlineReason, pinExplanation, retryPins, unpinLocation } from './placeMenus'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

function pin(state: ResolvedPin['state'], over: Partial<ResolvedPin> = {}): ResolvedPin {
  return { workerId: 'w1', pinId: 'pin', path: '/repo', state, ...over } as ResolvedPin
}

/** A store of pins whose account can change. */
function pinStore(over: Partial<CheckoutPinsStore>) {
  let current = true
  const pins = { captureAccount: () => () => current, ...over } as unknown as CheckoutPinsStore
  const changeAccount = () => {
    current = false
  }
  return { pins, changeAccount }
}

beforeEach(() => {
  document.body.innerHTML = '<div data-testid="workspace-item-ws-1"><button id="row"><span data-testid="workspace-title">Alpha</span></button></div>'
})
afterEach(() => {
  document.body.innerHTML = ''
  vi.clearAllMocks()
})

describe('pinExplanation', () => {
  it.each<[ResolvedPin['state'], string]>([
    ['missing', 'Restore it at the saved path, then retry.'],
    ['inaccessible', 'Check its permissions and Git metadata, then retry.'],
    ['offline', 'Reconnect it to verify this pin.'],
    ['unknown', 'Check the connection and retry.'],
    ['loading', 'The Worker is checking this pin.'],
    ['replaced', 'The folder or its Git metadata no longer matches this pin. Restore the original folder or unpin and pin the current folder again.'],
  ])('says for %s what the user can do', (state, text) => {
    expect(pinExplanation(pin(state))).toContain(text)
  })

  it('gives the difference that the Worker found, and nothing for a pin that works', () => {
    expect(pinExplanation(pin('replaced', { mismatch: 'The folder has another repository.' }))).toBe('The folder has another repository. Restore the original folder or unpin and pin the current folder again.')
    expect(pinExplanation(pin('ready'))).toBe('')
  })
})

describe('unpinLocation', () => {
  it('gives the focus to the workspace, because the row of the pin is gone', async () => {
    const removePins = vi.fn(async () => {})
    await unpinLocation(pinStore({ removePins } as Partial<CheckoutPinsStore>).pins, 'ws-1', ['pin'])
    expect(removePins).toHaveBeenCalledExactlyOnceWith('ws-1', ['pin'])
    expect(document.getElementById('row')).toHaveFocus()
    expect(toast.showWarnToast).not.toHaveBeenCalled()
  })

  it('reports a failure, but not to the next account', async () => {
    const refusal = new Error('refused')
    const removePins = vi.fn().mockRejectedValue(refusal)
    const store = pinStore({ removePins } as Partial<CheckoutPinsStore>)
    await unpinLocation(store.pins, 'ws-1', ['pin'])
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not unpin', refusal)
    expect(document.getElementById('row')).not.toHaveFocus()
    store.changeAccount()
    await unpinLocation(store.pins, 'ws-1', ['pin'])
    expect(toast.showWarnToast).toHaveBeenCalledOnce()
  })
})

describe('retryPins', () => {
  it('says why a pin still does not work', async () => {
    let state: ResolvedPin['state'] = 'missing'
    const store = pinStore({ resolvePins: vi.fn(async () => {}), forWorkspace: () => [pin('unknown', { pinId: 'other' }), pin(state)] } as unknown as Partial<CheckoutPinsStore>)
    await retryPins(store.pins, 'ws-1', ['pin'])
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith(pinExplanation(pin('missing')))
    state = 'ready'
    await retryPins(store.pins, 'ws-1', ['pin'])
    expect(toast.showWarnToast).toHaveBeenCalledOnce()
  })
})

describe('offlineReason', () => {
  it('gives the reason only for a Worker that is known to be offline', () => {
    expect(offlineReason(() => false, 'w1', 'offline')).toBe('offline')
    expect(offlineReason(() => true, 'w1', 'offline')).toBeUndefined()
    expect(offlineReason(undefined, 'w1', 'offline')).toBeUndefined()
  })
})
