import { createHash } from 'node:crypto'

/** The variable that the secret specs of OpenCode ask for. */
export const OPENCODE_SECRET_NAME = 'LEAPMUX_E2E_PROBE_KEY'

/** The scopes in which OpenCode keeps a secret: the project of the session, or every project. */
export type OpenCodeSecretScope = 'project' | 'global'

/** An uppercase POSIX name, which OpenCode requires of a secret, so that a shell command can read it as written. */
function requireSecretName(name: string): string {
  if (!/^[A-Z_][A-Z0-9_]*$/.test(name))
    throw new Error(`An OpenCode secret needs an uppercase POSIX name, not ${JSON.stringify(name)}.`)
  return name
}

/** The result of OpenCode's `request_secret` tool when the store holds the secret after the answer. */
export function openCodeSecretSetResult(name: string, scope: OpenCodeSecretScope): string {
  return `${requireSecretName(name)} is now set (${scope} scope) and available in shell commands.`
}

/**
 * A shell command that reads the secret `name` from the environment that OpenCode gives each shell command. It prints
 * the value, which OpenCode removes from the output, and the SHA-256 digest of the value, which OpenCode passes on. The
 * digest proves the value without showing it.
 */
export function openCodeSecretProbeCommand(name: string): string {
  const variable = `"$${requireSecretName(name)}"`
  return `printf 'value=%s\\n' ${variable}; printf '%s' ${variable} | shasum -a 256`
}

/**
 * OpenCode removes a value from tool output only from this length on, because a shorter value matches too much text
 * (`MIN_SECRET_LENGTH` of OpenCode's `env-secret/redact.ts`).
 */
const OPENCODE_SCRUBBED_LENGTH = 6

/**
 * The lines that {@link openCodeSecretProbeCommand} shows the model when the environment holds `secret` as `name`. An
 * empty `secret` stands for a variable that the environment lacks.
 */
export function openCodeSecretProbeLines(name: string, secret: string): string[] {
  const variable = requireSecretName(name)
  return [
    secret.length >= OPENCODE_SCRUBBED_LENGTH
      ? `value=[REDACTED:${variable}]`
      : `value=${secret}`,
    `${createHash('sha256').update(secret).digest('hex')}  -`,
  ]
}
