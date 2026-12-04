import assert from 'node:assert/strict'

export async function startupPage(context, deadline) {
  if (context.pages().length === 0) {
    const timeout = deadline - Date.now()
    assert.ok(timeout > 0, 'The packaged WebView did not attach before the startup deadline.')
    await context.waitForEvent('page', { timeout })
  }
  const pages = context.pages()
  assert.equal(pages.length, 1, 'the packaged window owns one WebView')
  return pages[0]
}
