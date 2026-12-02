export interface ParsedTransform {
  scale: number
  x: number
  y: number
}

/** Flush two animation frames so Panzoom's rAF transform writes settle. */
export async function flushAnimationFrames(): Promise<void> {
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
}

/** Parse `scale(s) translate(xpx[, ypx])` from a Panzoom transform string (CSSOM omits trailing `, 0px`). */
export function parseTransformString(raw: string): ParsedTransform {
  const m = /scale\(([^)]+)\)\s*translate\(([^,\s]+)px(?:,\s*([^)\s]+)px)?\)/.exec(raw)
  if (!m)
    throw new Error(`unexpected transform: "${raw}"`)
  return {
    scale: Number(m[1]),
    x: Number(m[2]),
    y: m[3] !== undefined
      ? Number(m[3])
      : 0,
  }
}

/** Parse the inline Panzoom transform on `el`. */
export function parseTransform(el: HTMLElement): ParsedTransform {
  return parseTransformString(el.style.transform)
}
