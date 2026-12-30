/**
 * The first control with a fault, in the order of the page. A fault without a control of its own has the focus itself, such
 * as the one of a folder that does not exist.
 */
export function firstFault(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>('[aria-invalid="true"], [data-fault]')
}
