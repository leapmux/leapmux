export const identityToken = /^[a-z_][\w-]{0,63}$/iu
export const dataAttributeName = /^data-[a-z][a-z0-9-]{0,47}$/u
export const lengthValue = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|deg|vh|vw|ch|fr)?$/u
export const paint = /^(?:#[a-f\d]{3,8}|[a-z]{1,24}|rgba?\([\d.,% /]{1,64}\)|hsla?\([\d.,% /a-z]{1,64}\)|oklch\([-\d.,+% /a-z]{1,64}\)|oklab\([-\d.,+% /]{1,64}\))$/iu
export const transformValue = /^(?:none|(?:(?:translate|translateX|translateY|rotate|scale|scaleX|scaleY)\([-\d,. %a-z]{1,40}\) ?){1,4})$/u

export function splitCssArgs(value: string, delimiter: ',' | ' ' | '/'): string[] | undefined {
  const parts: string[] = []
  let current = ''
  let depth = 0
  let quote = ''
  for (let i = 0; i < value.length; i++) {
    const ch = value[i]!
    if (quote) {
      current += ch
      if (ch === quote)
        quote = ''
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      current += ch
      continue
    }
    if (ch === '(')
      depth++
    else if (ch === ')')
      depth--
    if (depth < 0)
      return undefined
    if (depth === 0 && ch === delimiter) {
      const trimmed = current.trim()
      if (trimmed)
        parts.push(trimmed)
      else if (delimiter !== ' ')
        return undefined
      current = ''
      continue
    }
    current += ch
  }
  if (quote || depth !== 0)
    return undefined
  const trimmed = current.trim()
  if (trimmed)
    parts.push(trimmed)
  else if (delimiter !== ' ' && parts.length > 0)
    return undefined
  return parts
}
