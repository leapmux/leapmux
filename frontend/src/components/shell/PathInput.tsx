import type { Component, JSX } from 'solid-js'
import type { PathFlavor } from '~/lib/paths'
import { createEffect, createMemo, createSignal, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { detectFlavor, isAbsolute, tildify, untildify } from '~/lib/paths'
import * as styles from './PathInput.css'

export interface PathInputProps {
  /** The path to display, in the worker's flavor. Shown tildified. */
  selectedPath: string
  /** The worker's home directory, used to abbreviate and expand `~`. */
  homeDir?: string
  /**
   * The worker's path flavor, which decides what an absolute path looks like.
   *
   * Undefined until the worker reports its OS. The tilde helpers already sniff
   * the path when the flavor is absent; the mismatch hint below stays silent,
   * because "this looks like a Windows path but the worker expects POSIX
   * paths" is a guess whenever the worker has not said which it expects.
   */
  flavor?: PathFlavor
  /** Called with an expanded, worker-flavored path on Enter or on blur. */
  onSubmit: (path: string) => void
  /**
   * A control at the LEFT end of the path row, sharing its box: the picker's
   * Windows drive selector.
   *
   * A SLOT, not the control. This component's job is one input, and a drive
   * list needs a worker id, an RPC and the picker's own setter, none of which
   * belongs here. The row's CHROME does belong here -- the padding, the bottom
   * border, and the flavor hint below the row rather than beside the input --
   * which is why the slot sits inside the box instead of the caller wrapping
   * both in a row of its own.
   */
  leading?: JSX.Element
}

/**
 * The "type a path" box above a directory picker.
 *
 * It belongs to the PICKER, where choosing a directory IS the task. The sidebar
 * hosted the same box until this component was extracted, bound to the tree's
 * SELECTED path -- typing one jumped the tree there. That capability was
 * dropped deliberately along with the box; the sidebar now navigates by
 * clicking and by "Locate Active File". Do not describe the sidebar's box as
 * having led nowhere: it worked, and the tree still scrolls to whatever
 * `selectedPath` becomes, which is how this box drives the picker's tree.
 */
export const PathInput: Component<PathInputProps> = (props) => {
  const [inputValue, setInputValue] = createSignal('')

  const displayedPath = createMemo(() => tildify(props.selectedPath, props.homeDir, props.flavor))
  createEffect(() => setInputValue(displayedPath()))

  const submitPath = (raw: string) => {
    if (raw === displayedPath() && props.selectedPath) {
      props.onSubmit(props.selectedPath)
      return
    }
    const expanded = untildify(raw, props.homeDir, props.flavor)
    if (expanded !== raw || isAbsolute(raw, props.flavor)) {
      props.onSubmit(expanded)
      return
    }
    const trimmed = raw.trim()
    if (trimmed)
      props.onSubmit(untildify(trimmed, props.homeDir, props.flavor))
  }

  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'Enter' && !e.repeat && !isImeKeyEvent(e)) {
      e.preventDefault()
      submitPath(inputValue())
    }
  }

  const handleBlur = () => {
    const value = inputValue()
    if (!value)
      return
    // Avoid re-emitting the displayed tildified value.
    if (value === displayedPath())
      return
    submitPath(value)
  }

  const flavorHint = createMemo(() => {
    if (!props.flavor)
      return null
    const raw = inputValue().trim()
    if (!raw || raw.startsWith('~'))
      return null
    const rawFlavor = detectFlavor(raw)
    if (!isAbsolute(raw, rawFlavor))
      return null
    if (rawFlavor === props.flavor)
      return null
    return props.flavor === 'win32'
      ? 'This looks like a POSIX path, but the Worker expects Windows paths.'
      : 'This looks like a Windows path, but the Worker expects POSIX paths.'
  })

  return (
    <>
      <div class={styles.pathInput}>
        {props.leading}
        <Tooltip text={props.selectedPath} showWhen="clipped">
          <input
            type="text"
            value={inputValue()}
            onInput={e => setInputValue(e.currentTarget.value)}
            // Direct listener so preventDefault() fires before Dialog's keydown handler.
            on:keydown={handleKeyDown}
            onBlur={handleBlur}
            placeholder="Enter path…"
          />
        </Tooltip>
      </div>
      <Show when={flavorHint()}>
        {hint => (
          <div class={styles.pathHint} data-testid="path-flavor-hint">{hint()}</div>
        )}
      </Show>
    </>
  )
}
