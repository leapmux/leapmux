import { describe, expect, it } from 'vitest'
import { createLeasedConnection } from './connectionLease'

describe('createLeasedConnection', () => {
  it('follows its newest lease and ignores a replaced one', () => {
    const connection = createLeasedConnection()
    expect(connection.status()).toBe('idle')
    const old = connection.lease()
    old.set('open')
    const current = connection.lease()
    current.set('error', 'The channel closed.')
    old.set('open')
    old.end()
    expect(connection.status()).toBe('error')
    expect(connection.error()).toBe('The channel closed.')
    current.end()
    expect(connection.status()).toBe('idle')
    expect(connection.error()).toBeUndefined()
  })

  it.each(['error', 'refused'] as const)('keeps the reason of the status %s until the stream connects again', (status) => {
    const connection = createLeasedConnection()
    const lease = connection.lease()
    lease.set(status, 'The Hub refused the connection.')
    expect(connection.status()).toBe(status)
    expect(connection.error()).toBe('The Hub refused the connection.')
    lease.set('connecting', 'not an error')
    expect(connection.error()).toBeUndefined()
  })

  it('ends the right of the present lease when it clears', () => {
    const connection = createLeasedConnection()
    const lease = connection.lease()
    lease.set('open')
    connection.clear()
    lease.set('open')
    expect(connection.status()).toBe('idle')
  })
})
