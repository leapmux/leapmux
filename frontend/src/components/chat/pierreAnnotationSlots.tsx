import type { DiffLineAnnotation, LineAnnotation } from '@pierre/diffs'
import type { Accessor, JSX } from 'solid-js'
import { getLineAnnotationName } from '@pierre/diffs'
import { For, Show } from 'solid-js'
import { insert } from 'solid-js/web'
import { plainCodeAnnotationRow } from './pierrePlainStyles.css'

export function sameSlotNames(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, idx) => name === b[idx])
}

export function uniqueAnnotationSlotNames(
  annotations: readonly (LineAnnotation | DiffLineAnnotation)[] | undefined,
): string[] {
  if (!annotations || annotations.length === 0)
    return []
  const seen = new Set<string>()
  const names: string[] = []
  for (const ann of annotations) {
    const name = getLineAnnotationName(ann)
    if (!seen.has(name)) {
      seen.add(name)
      names.push(name)
    }
  }
  return names
}

/**
 * Mounts direct Light-DOM slot elements onto a `<diffs-container>` host without `<Portal>`
 * so Shadow DOM `<slot name={slotName}>` distributes them natively, keyed by primitive
 * `slotName` so sibling draft changes never remount an open editor.
 */
export function usePierreAnnotationSlots(
  host: HTMLElement,
  markerLabel: string,
  slotNames: Accessor<readonly string[]>,
  renderAnnotationSlot: Accessor<((slotName: string) => JSX.Element) | undefined>,
): void {
  const annotationMarker = document.createComment(markerLabel)
  host.appendChild(annotationMarker)
  insert(host, () => (
    <Show when={renderAnnotationSlot()}>
      {renderSlot => (
        <For each={slotNames()}>
          {slotName => (
            <div
              data-annotation-slot=""
              data-inline-comment-overlay=""
              data-selection-skip=""
              data-no-tap-select=""
              slot={slotName}
              style={{ 'white-space': 'normal' }}
            >
              {renderSlot()(slotName)}
            </div>
          )}
        </For>
      )}
    </Show>
  ), annotationMarker)
}

export function PlainCodeAnnotationSlot(props: {
  slotName: string | undefined
  slotNames: ReadonlySet<string>
  renderAnnotationSlot: ((slotName: string) => JSX.Element) | undefined
}): JSX.Element {
  // The accessor of `Show` compares the function, so the slot renders again only for another one. A direct read of the
  // prop would follow the whole condition of the host, which changes with each card.
  return (
    <Show when={props.slotName && props.slotNames.has(props.slotName) ? props.renderAnnotationSlot : undefined}>
      {renderSlot => (
        <div
          class={plainCodeAnnotationRow}
          data-annotation-slot=""
          data-inline-comment-overlay=""
          data-selection-skip=""
          data-no-tap-select=""
        >
          {renderSlot()(props.slotName!)}
        </div>
      )}
    </Show>
  )
}
