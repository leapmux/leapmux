import { beforeEach, describe, expect, it, vi } from 'vitest'
import { listBrowserProfiles, profileNameError } from './browserProfiles'

const listProfilesRpc = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({
  workerBrowser: { listBrowserProfiles: listProfilesRpc },
}))

beforeEach(() => {
  listProfilesRpc.mockReset()
})

describe('profileNameError', () => {
  it('accepts every name that the Worker accepts', () => {
    for (const name of [
      'a',
      'a-1',
      'a-',
      'work',
      '0',
      '0-a',
      'a'.repeat(32),
    ])
      expect(profileNameError(name), name).toBeUndefined()
  })

  it('states the rule for every name that the Worker refuses', () => {
    for (const name of [
      '',
      '-a',
      'A',
      'a/b',
      '..',
      'a b',
      'a_b',
      'a'.repeat(33),
      // A line break must not end the match early, and a letter that is not
      // ASCII is no lowercase letter of the rule.
      'a\n',
      'a\nb',
      ' a',
      'caf\u00E9',
    ]) {
      expect(profileNameError(name), name)
        .toBe('A profile name is 1 to 32 lowercase letters, digits, or hyphens, and starts with a letter or a digit.')
    }
  })
})

describe('listBrowserProfiles', () => {
  it('asks the Worker for its profiles', async () => {
    listProfilesRpc.mockResolvedValue({
      profiles: ['home', 'work'],
    })
    await expect(listBrowserProfiles('w-1')).resolves.toEqual(['home', 'work'])
    expect(listProfilesRpc).toHaveBeenCalledWith('w-1', {})
  })

  it('passes a refusal of the Worker on', async () => {
    listProfilesRpc.mockRejectedValue(new Error('browsers are disabled on this Worker'))
    await expect(listBrowserProfiles('w-1')).rejects.toThrow('browsers are disabled on this Worker')
  })
})
