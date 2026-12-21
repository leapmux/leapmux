import type { ChildProcess } from 'node:child_process'

/** Keep fixture secrets off command lines and report a broken pipe without printing its contents. */
export function withPrivateInput<T>(child: ChildProcess, input: string, completion: Promise<T>): Promise<T> {
  if (!child.stdin)
    return Promise.reject(new Error('The fixture requires a private input pipe.'))
  const stdin = child.stdin
  const failed = new Promise<never>((_, reject) => {
    stdin.once('error', (error: NodeJS.ErrnoException) => {
      // A child that exits before reading stdin (for example, an early CLI
      // refusal or a stub binary) produces EPIPE. Let `completion` report the
      // child's exit outcome instead of racing ahead with a generic pipe error.
      if (error.code === 'EPIPE')
        return
      reject(error)
    })
    stdin.end(input)
  })
  return Promise.race([completion, failed])
}
