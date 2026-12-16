import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { createTerminalPresence } from './terminalPresence'

describe('createTerminalPresence', () => {
  it('stays active at epoch 0 when this client is the sole leader', () => {
    createRoot((dispose) => {
      const [bootstrapped, setBootstrapped] = createSignal(false)
      const [activeClientId, setActiveClientId] = createSignal('')
      const [effectiveClientId, setEffectiveClientId] = createSignal('')
      const presence = createTerminalPresence({ bootstrapped, activeClientId, effectiveClientId })

      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(0)

      setEffectiveClientId('desktop-1')
      setActiveClientId('desktop-1')
      setBootstrapped(true)
      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(0)
      dispose()
    })
  })

  it('yields and bumps the epoch when another client takes presence, then re-activates on reclaim', () => {
    createRoot((dispose) => {
      const [bootstrapped] = createSignal(true)
      const [activeClientId, setActiveClientId] = createSignal('desktop-1')
      const [effectiveClientId] = createSignal('desktop-1')
      const presence = createTerminalPresence({ bootstrapped, activeClientId, effectiveClientId })

      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(0)

      setActiveClientId('mobile-1')
      expect(presence.active()).toBe(false)
      expect(presence.epoch()).toBe(1)

      // Switching between two other remote clients keeps this client inactive without losing the bump.
      setActiveClientId('tablet-1')
      expect(presence.active()).toBe(false)
      expect(presence.epoch()).toBe(1)

      setActiveClientId('desktop-1')
      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(1)

      // A second handoff bumps the epoch again.
      setActiveClientId('mobile-1')
      expect(presence.active()).toBe(false)
      expect(presence.epoch()).toBe(2)
      dispose()
    })
  })

  it('bumps the epoch when mounting in the background while another client already leads', () => {
    createRoot((dispose) => {
      const [bootstrapped] = createSignal(true)
      const [activeClientId, setActiveClientId] = createSignal('mobile-1')
      const [effectiveClientId] = createSignal('desktop-1')
      const presence = createTerminalPresence({ bootstrapped, activeClientId, effectiveClientId })

      expect(presence.active()).toBe(false)
      expect(presence.epoch()).toBe(1)

      setActiveClientId('desktop-1')
      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(1)
      dispose()
    })
  })

  it('bumps the epoch across a disconnect so waking clients re-sync sizes even if elected directly', () => {
    createRoot((dispose) => {
      const [bootstrapped, setBootstrapped] = createSignal(true)
      const [activeClientId, setActiveClientId] = createSignal('desktop-1')
      const [effectiveClientId] = createSignal('desktop-1')
      const presence = createTerminalPresence({ bootstrapped, activeClientId, effectiveClientId })

      expect(presence.epoch()).toBe(0)

      // Laptop sleeps and drops /ws/userevents; mobile resizes and later disconnects.
      setActiveClientId('')
      setBootstrapped(false)
      expect(presence.epoch()).toBe(1)

      // Laptop wakes and Hub elects it directly as leader.
      setActiveClientId('desktop-1')
      setBootstrapped(true)
      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(1)
      dispose()
    })
  })

  it('stays active without bumping the epoch when bootstrapped with no active client claimed', () => {
    createRoot((dispose) => {
      const [bootstrapped] = createSignal(true)
      const [activeClientId, setActiveClientId] = createSignal('')
      const [effectiveClientId] = createSignal('desktop-1')
      const presence = createTerminalPresence({ bootstrapped, activeClientId, effectiveClientId })

      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(0)

      // Claiming leadership afterwards does not cause a spurious resize bump.
      setActiveClientId('desktop-1')
      expect(presence.active()).toBe(true)
      expect(presence.epoch()).toBe(0)
      dispose()
    })
  })
})
