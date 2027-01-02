import { describe, expect, it } from 'vitest'
import wire from '../../../contracts/wire.json'
import { isCredentialRevocation, isFinalCloseCode } from './wsCloseCodes'

describe('isFinalCloseCode', () => {
  it.each([1002, 1008])('stops the retry loop on %i', (code) => {
    expect(isFinalCloseCode(code)).toBe(true)
  })

  it.each([1000, 1001, 1006, 1012, 1013])('lets the caller reconnect after %i', (code) => {
    expect(isFinalCloseCode(code)).toBe(false)
  })
})

describe('isCredentialRevocation', () => {
  // The reasons come from the contract file, so a new reason fails here until
  // somebody decides whether it ends the credential.
  it.each(Object.values(wire.closeReasons))('reads the contract reason %s as a refusal with a valid credential', (reason) => {
    expect(isCredentialRevocation({ code: 1008, reason })).toBe(false)
  })

  it.each(['credential', ''])('reads a policy violation with the reason %j as a revocation', (reason) => {
    expect(isCredentialRevocation({ code: 1008, reason })).toBe(true)
  })

  it.each([1000, 1002, 1006])('never reads the code %i as a revocation', (code) => {
    expect(isCredentialRevocation({ code, reason: 'credential' })).toBe(false)
  })
})
