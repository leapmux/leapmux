/**
 * The environment variables that point git at one repository, index, or object store. Git exports them to each hook
 * that it runs, so a process that a hook starts inherits them, and every git command of that process then acts on
 * that repository, whatever its working directory. A fixture repository or a test repository must never inherit them.
 */
export const REPOSITORY_GIT_ENV_KEYS = [
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_COMMON_DIR',
  'GIT_INDEX_FILE',
  'GIT_OBJECT_DIRECTORY',
  'GIT_ALTERNATE_OBJECT_DIRECTORIES',
] as const

/** Delete each variable of REPOSITORY_GIT_ENV_KEYS from `env`, and return `env`. */
export function deleteRepositoryGitEnv<T extends Record<string, string | undefined>>(env: T): T {
  for (const key of REPOSITORY_GIT_ENV_KEYS)
    delete env[key]
  return env
}
