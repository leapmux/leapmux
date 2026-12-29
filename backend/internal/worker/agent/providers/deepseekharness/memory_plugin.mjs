import { readFileSync } from 'node:fs'

export const name = 'leapmux-memory'
export const inject = ['systemPrompt']

/** Add the shared memory to the system prompt, after the instructions for the tools. */
export function apply(ctx, config) {
  const text = readFileSync(config.file, 'utf8')
  ctx.systemPrompt.section({
    name: 'leapmux-memory',
    order: ctx.systemPrompt.getSectionOrder('TOOLS_SDK') + 1,
    // An entry can hold `{{...}}`, which is no variable of a prompt.
    interpolate: false,
    text: () => text,
  })
}
