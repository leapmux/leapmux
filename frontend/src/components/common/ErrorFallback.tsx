import type { Component } from 'solid-js'
import { showInfoToast } from '~/components/common/Toast'
import { useResolvedStack } from '~/hooks/useResolvedStack'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './ErrorFallback.css'

export interface ErrorFallbackProps {
  /**
   * Typed `unknown` because that is what it is. Solid hands the fallback
   * whatever was thrown -- its own signature says `any` -- and `throw 'oops'`
   * is legal JavaScript, so narrowing to `Error` here would only be a claim the
   * component then has to defend against at runtime anyway.
   */
  error: unknown
  /**
   * Clear the error and re-render the boundary's children. How much of the app
   * that rebuilds is the boundary's choice, not this component's -- see the two
   * boundaries in `app.tsx`.
   */
  reset: () => void
}

/**
 * The presentation for a caught render error, shared by every `ErrorBoundary`
 * so a failure looks and behaves the same wherever it is contained.
 *
 * "Try again" is worth offering even though a deterministic fault lands
 * straight back here: the errors that reach a boundary are not all
 * deterministic. A dev-mode HMR update that re-renders a consumer against a
 * half-patched module graph is the motivating case -- the next render, against
 * the settled graph, succeeds. Before this, the only exit was a page reload,
 * which also threw away the auth session and every bit of shell state.
 */
export const ErrorFallback: Component<ErrorFallbackProps> = (props) => {
  const stack = useResolvedStack(() => props.error instanceof Error
    ? props.error.stack
    : undefined)

  // `formatErrorMessage` returns `Error.message` verbatim, and an EMPTY one is a
  // deliberate part of its contract (`errors.test.ts` pins it): a handler that
  // throws a message-less Error is saying "no message", which every other caller
  // can render as nothing. This one cannot -- `new Error('')` with no stack would
  // leave the <pre> holding `"\n\n"`, i.e. the boundary's entire payload gone.
  // Substituted here rather than by widening the shared helper.
  const message = () => formatErrorMessage(props.error) || 'Unknown error'
  const displayText = () => `${message()}\n\n${stack() ?? ''}`

  const handleCopy = async () => {
    if (await copyTextToClipboard(displayText()))
      showInfoToast('Stack trace copied to clipboard')
  }

  return (
    <div class={styles.container} role="alert" data-testid="error-fallback">
      <h1>Uncaught Error</h1>
      <div class={styles.traceColumn}>
        <pre class={styles.trace} onClick={() => void handleCopy()}>
          {displayText()}
        </pre>
        <button type="button" class="outline" onClick={() => props.reset()}>
          Try again
        </button>
      </div>
    </div>
  )
}

/**
 * Adapts Solid's `(error, reset)` fallback signature to {@link ErrorFallback}.
 *
 * Lives here rather than beside each boundary so every one of them shares a
 * single wiring. The app-level boundary spent its whole existence passing a
 * one-argument fallback, which silently dropped `reset` and left the screen
 * with no way out but a page reload.
 */
export function renderErrorFallback(error: unknown, reset: () => void) {
  return <ErrorFallback error={error} reset={reset} />
}
