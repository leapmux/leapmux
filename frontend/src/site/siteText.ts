declare global {
  interface Window {
    /** The texts of the page's language by their English text. `site/layouts/_partials/custom/head-end.html` writes it. */
    __lmText?: Record<string, string>
  }
}

/**
 * Return a text of a site widget in the language of the page. An English page has no other texts, so it shows `english`.
 * `site/data/script_text.yaml` lists each text, and `task test-site` compares that list with the calls of this function.
 */
export function siteText(english: string): string {
  return window.__lmText?.[english] ?? english
}
