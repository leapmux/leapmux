/**
 * Read the shared token-style rules that `syntaxStyleClass` injected into this
 * thread's dedicated `<style>`, normalized to compact `.selector{decl}` form.
 *
 * Production injects via CSSOM `insertRule`, so rules live in `el.sheet`, not
 * `el.textContent`. Strips jsdom serialization spacing so tests can assert
 * `.toContain('.hl-xxxx{--hls-light:#123;...}')`. Returns `''` when absent.
 */
export function readInjectedSyntaxRules(): string {
  const el = document.querySelector<HTMLStyleElement>('style[data-syntax-style-classes]')
  if (!el?.sheet)
    return ''
  return Array.from(el.sheet.cssRules)
    .map(rule => rule.cssText.replace(/\s+/g, '').replace(/;\}/g, '}'))
    .join('')
}
