/**
 * The attribute that marks an anchor as untrusted: an agent wrote its text and
 * its address, so the two may disagree on purpose.
 *
 * `rehypeMarkdownLinks` puts it on every anchor that survives the markdown
 * hardening pass, which is why no render path has to remember it. The few
 * agent-written anchors that markdown does not build -- a web-search result,
 * a tool title, an image link -- set it themselves.
 *
 * An anchor WITHOUT it is first-party, and the app's own copy is not a
 * deception risk. `AboutDialog` is the reason the default runs this way round:
 * its licence link reads "Functional Source License, Version 1.1" over a
 * leapmux.dev address, which is an honest label and a mismatch at once.
 */
export const UNTRUSTED_LINK_ATTRIBUTE = 'data-untrusted-link'
