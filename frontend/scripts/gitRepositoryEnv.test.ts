import { describe, expect, it } from 'vitest'
import { deleteRepositoryGitEnv, REPOSITORY_GIT_ENV_KEYS } from './gitRepositoryEnv'

describe('deleteRepositoryGitEnv', () => {
  it('deletes every variable that points git at a repository', () => {
    const env: Record<string, string | undefined> = Object.fromEntries(
      REPOSITORY_GIT_ENV_KEYS.map(key => [key, `/outer/${key}`]),
    )

    deleteRepositoryGitEnv(env)

    expect(Object.keys(env)).toEqual([])
  })

  it('keeps every other variable, the other git variables included', () => {
    const env: Record<string, string | undefined> = {
      GIT_DIR: '/outer/.git',
      GIT_AUTHOR_NAME: 'Fixture',
      GIT_CONFIG_GLOBAL: '/dev/null',
      HOME: '/home/fixture',
      PATH: '/usr/bin',
    }

    deleteRepositoryGitEnv(env)

    expect(env).toEqual({
      GIT_AUTHOR_NAME: 'Fixture',
      GIT_CONFIG_GLOBAL: '/dev/null',
      HOME: '/home/fixture',
      PATH: '/usr/bin',
    })
  })

  it('deletes a variable that holds an empty or an absent value', () => {
    const env: Record<string, string | undefined> = { GIT_DIR: '', GIT_WORK_TREE: undefined }

    deleteRepositoryGitEnv(env)

    expect('GIT_DIR' in env).toBe(false)
    expect('GIT_WORK_TREE' in env).toBe(false)
  })

  it('returns the same object, and accepts an environment without any of the variables', () => {
    const env: Record<string, string | undefined> = { PATH: '/usr/bin' }

    expect(deleteRepositoryGitEnv(env)).toBe(env)
    expect(env).toEqual({ PATH: '/usr/bin' })
    expect(deleteRepositoryGitEnv({})).toEqual({})
  })
})
