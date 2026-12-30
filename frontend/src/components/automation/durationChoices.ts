import type { SelectMenuOption } from '~/components/common/SelectMenu'

/** The entries of a menu with numbers. A stored number that the menu does not have stands among them, in its order. */
export function choicesWith(offered: readonly number[], present: number, label: (value: number) => string): SelectMenuOption[] {
  return [...new Set([...offered, present])]
    .sort((a, b) => a - b)
    .map(value => ({ value: String(value), label: label(value) }))
}
