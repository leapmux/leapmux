// Vitest checks these literal values against CSS Tree and both preview validators.
// Playwright compares the projected rules with each browser's CSSOM.
export const previewCssLiterals = [
  ['font', 'small-caps 600 14px Georgia, serif'],
  ['font', 'italic 475 16px serif'],
  ['font-weight', '1'],
  ['font-weight', '475'],
  ['font-weight', '475.5'],
  ['font-weight', '1000'],
  ['font-family', 'Open Sans, Arial, sans-serif'],
  ['font-size', 'medium'],
  ['text-decoration', 'underline dotted currentColor'],
  ['font-variant-numeric', 'lining-nums tabular-nums'],
  ['border-radius', '1em 2em / 0 50%'],
  ['border-width', 'thin medium thick'],
  ['border-color', 'transparent red'],
  ['flex', '1 1 min-content'],
  ['grid-template-columns', 'minmax(0, 1fr) 12rem'],
  ['grid-template-columns', 'repeat(3, minmax(0, 1fr))'],
  ['grid-template-columns', 'repeat(auto-fit, minmax(18ch, 1fr))'],
  ['grid-template-columns', 'repeat(2, minmax(10vw, min-content))'],
  ['grid-template-columns', 'repeat(2, minmax(1.625rem, 1fr))'],
  ['grid-template-columns', 'repeat(auto-fill, minmax(10vmin, 1fr))'],
  ['background', 'radial-gradient(circle at center, red, blue)'],
  ['background', 'linear-gradient(to right, transparent, #fff) center / cover no-repeat'],
  ['background', 'conic-gradient(from 90deg at center, #0f766e 0deg 90deg, transparent 90deg 360deg)'],
  ['background', 'conic-gradient(red 0%, blue 50%, red 100%)'],
  ['background-image', 'conic-gradient(from -45deg, red 0.25turn, blue 0.75turn)'],
] as const

// These declarations have valid CSS grammar but exceed the preview policy.
export const excludedCssLiterals = [
  ['position', 'fixed'],
  ['background', 'red fixed'],
  ['background', 'fixed'],
  ['background-image', 'url(example.png)'],
  ['z-index', '101'],
] as const
