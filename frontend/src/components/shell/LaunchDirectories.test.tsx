import { describe, expect, it } from 'vitest'
import { changeDirectories } from './LaunchDirectories'

describe('LaunchDirectories', () => {
  it('keeps ordered roots when the user promotes an extra and removes the previous primary', () => {
    const start = {
      workingDir: '/a',
      additionalDirs: ['/b', '/c'],
    }
    const changed = changeDirectories(start, 'promote', 0)
    expect(changed).toEqual({
      workingDir: '/b',
      additionalDirs: ['/a', '/c'],
    })
    expect(changeDirectories(changed, 'remove', 0)).toEqual({
      workingDir: '/b',
      additionalDirs: ['/c'],
    })
    expect(changeDirectories(start, 'remove', -1)).toEqual(start)
    expect(changeDirectories({ workingDir: '/b', additionalDirs: [] }, 'remove', -1)).toEqual({ workingDir: '', additionalDirs: [] })
  })
})
