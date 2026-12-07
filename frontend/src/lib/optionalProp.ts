/**
 * Build a single-property object when `value` is defined, or an empty object
 * when `value` is `undefined`. Used with JSX spreads so `exactOptionalPropertyTypes`
 * receives an absent prop rather than `{ prop: undefined }`.
 */
export function optionalProp<K extends string, V>(key: K, value: V | undefined): { [P in K]?: V } {
  return value === undefined
    ? {}
    : { [key]: value } as { [P in K]?: V }
}
