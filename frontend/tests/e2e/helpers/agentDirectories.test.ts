import { expect, it } from 'vitest'
import { directoryRefusal, directoryVerdict } from './agentDirectories'

it('requires separate current root markers and rejects reversed or shared evidence', () => {
  expect(directoryVerdict('1 A', '1 B', 'A', 'B')).toBe(true)
  expect(directoryVerdict('1 B', '1 A', 'A', 'B')).toBe(false)
  expect(directoryVerdict('A B', 'A B', 'A', 'B')).toBe(false)
  expect(directoryVerdict('', '', '', '')).toBe(false)
})

it('distinguishes admission and negotiation refusals from startup failures', () => {
  expect(directoryRefusal('the provider did not advertise ACP additional directories', true)).toBe(true)
  expect(directoryRefusal('the provider did not advertise ACP additional directories', false)).toBe(false)
  expect(directoryRefusal('the selected provider does not support additional directories for this launch', false)).toBe(true)
  expect(directoryRefusal('startup failed', false)).toBe(false)
})
