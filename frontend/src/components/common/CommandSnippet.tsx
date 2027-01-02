import type { CommandTarget } from '~/context/CommandTerminalContext'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import SquareTerminal from 'lucide-solid/icons/square-terminal'
import { onCleanup, onMount, Show, useContext } from 'solid-js'
import { CommandTerminalContext } from '~/context/CommandTerminalContext'
import { useCopyButton } from '~/hooks/useCopyButton'
import * as styles from './CommandSnippet.css'
import { Icon } from './Icon'
import { Tooltip } from './Tooltip'

interface CommandSnippetProps {
  command: string
  copyLabel?: string
  testId?: string
  tooltip?: string
  copyTestId?: string
  class?: string
  /** Only a dedicated Worker setup field or a fixed command can supply a target. */
  target?: CommandTarget | undefined
  /**
   * Checks the page again after **Run in Terminal**: when the terminal printed
   * nothing for a moment, when it ends or closes, and when the focus comes back
   * to the page. The page stays visible beside a floating terminal, so nothing
   * else tells it that the command did its work.
   */
  onSettled?: (() => void) | undefined
}

/**
 * The element around the command whose top holds the problem. A floating
 * terminal does not cover it from its top to the buttons of the command, when
 * the workspace has the space.
 */
export const COMMAND_CONTEXT_ATTRIBUTE = 'data-command-context'
/** The page that holds the command. The focus that comes back to it checks the page again. */
export const COMMAND_PAGE_ATTRIBUTE = 'data-command-page'

export function CommandSnippet(props: CommandSnippetProps) {
  const copy = useCopyButton(() => props.command)
  const terminals = useContext(CommandTerminalContext)
  let root!: HTMLDivElement
  let launched = false
  let mouseDown = false
  let pendingReturn = false
  let disposed = false
  let returnTask: ReturnType<typeof setTimeout> | undefined
  const context = () => root.closest<HTMLElement>(`[${COMMAND_CONTEXT_ATTRIBUTE}]`) ?? root
  const page = () => root.closest<HTMLElement>(`[${COMMAND_PAGE_ATTRIBUTE}]`) ?? context()
  const canRun = () => Boolean(props.command && props.target && terminals?.canOpen(props.target))
  // A stable function, so that the terminals forget exactly this page.
  const settled = () => props.onSettled?.()

  const cancelPendingReturn = () => {
    pendingReturn = false
    clearTimeout(returnTask)
    returnTask = undefined
  }

  const flushPendingReturn = () => {
    if (disposed || !pendingReturn)
      return
    cancelPendingReturn()
    settled()
  }

  onMount(() => {
    // A page that a check rendered anew still hears from the terminal of its command.
    if (props.target && props.onSettled && terminals?.follow?.(props.target, props.command, settled))
      launched = true
    const element = page()
    const win = element.ownerDocument.defaultView ?? window
    const onMouseDown = () => {
      mouseDown = true
    }
    const onMouseEnd = () => {
      mouseDown = false
      if (!pendingReturn || returnTask !== undefined)
        return
      // Browsers dispatch mouseup and click in the same task. Scheduling a new task
      // runs the check after click (or after a release or drag that produced no click),
      // so the check cannot disable or remove the clicked control before its handler runs.
      returnTask = setTimeout(flushPendingReturn, 0)
    }
    const onWindowBlur = () => {
      mouseDown = false
      cancelPendingReturn()
    }
    const returned = (event: FocusEvent) => {
      if (!launched || (event.relatedTarget instanceof Node && element.contains(event.relatedTarget)))
        return
      // A mouse press moves focus before click fires; wait until the press ends.
      if (mouseDown) {
        pendingReturn = true
        return
      }
      settled()
    }
    win.addEventListener('mousedown', onMouseDown, true)
    win.addEventListener('mouseup', onMouseEnd, true)
    win.addEventListener('dragend', onMouseEnd, true)
    win.addEventListener('blur', onWindowBlur)
    element.addEventListener('focusin', returned)
    onCleanup(() => {
      disposed = true
      cancelPendingReturn()
      win.removeEventListener('mousedown', onMouseDown, true)
      win.removeEventListener('mouseup', onMouseEnd, true)
      win.removeEventListener('dragend', onMouseEnd, true)
      win.removeEventListener('blur', onWindowBlur)
      element.removeEventListener('focusin', returned)
    })
  })
  onCleanup(() => terminals?.forget?.(settled))

  const run = () => {
    const target = props.target
    if (!target || !terminals)
      return
    cancelPendingReturn()
    launched = true
    // The problem comes before the command, so the area to keep visible ends below its buttons.
    const area = context().getBoundingClientRect()
    const box = root.getBoundingClientRect()
    terminals.open(target, props.command, {
      avoid: { left: area.left, top: area.top, width: area.width, height: Math.max(box.bottom - area.top, 0) },
      onSettled: settled,
    })
  }

  return (
    <div
      ref={root}
      class={props.class ? `${styles.commandBox} ${props.class}` : styles.commandBox}
      classList={{ [styles.commandBoxStacked]: canRun() }}
    >
      <code
        class={styles.commandCode}
        classList={{ [styles.commandCodeStacked]: canRun() }}
        data-testid={props.testId}
      >
        {props.command}
      </code>
      <div class={styles.actions}>
        <Tooltip text={props.tooltip} ariaLabel>
          <button
            type="button"
            class="outline small"
            data-testid={props.copyTestId ?? (props.testId && `${props.testId}-copy`)}
            onClick={() => void copy.copy()}
          >
            <Icon icon={copy.copied() ? Check : Copy} size="xs" aria-hidden="true" />
            {copy.copied() ? 'Copied' : (props.copyLabel ?? 'Copy')}
          </button>
        </Tooltip>
        <Show when={canRun()}>
          <button
            type="button"
            class="small"
            onClick={(event) => {
              event.stopPropagation()
              run()
            }}
          >
            <Icon icon={SquareTerminal} size="xs" />
            Run in Terminal
          </button>
        </Show>
      </div>
    </div>
  )
}
