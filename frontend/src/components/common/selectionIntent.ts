import { composedContains } from '~/lib/shadowDomSelection'

const elementSelectionEvent = 'leapmux-element-selection'

interface ElementSelection {
  source: HTMLElement
  trigger: HTMLElement
  excerpt: string
}

export function selectElement(trigger: HTMLElement, source: HTMLElement, excerpt: string): void {
  trigger.dispatchEvent(new CustomEvent<ElementSelection>(elementSelectionEvent, {
    bubbles: true,
    composed: true,
    detail: { trigger, source, excerpt },
  }))
}

export function onElementSelection(wrapper: HTMLElement, receive: (selection: ElementSelection) => void): () => void {
  const dispatch = (event: Event) => {
    const { detail } = event as CustomEvent<ElementSelection>
    if (detail && composedContains(wrapper, detail.source) && composedContains(detail.source, detail.trigger)) {
      event.stopPropagation()
      receive(detail)
    }
  }
  wrapper.addEventListener(elementSelectionEvent, dispatch)
  return () => wrapper.removeEventListener(elementSelectionEvent, dispatch)
}
