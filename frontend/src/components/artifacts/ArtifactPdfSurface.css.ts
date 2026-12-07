import { style } from '@vanilla-extract/css'

// A PDF page is white paper in every theme, as in a browser's PDF viewer, so
// its colour is not a palette role. PDF.js paints the same white when it
// renders a page. This fill covers the moment after a resize clears the canvas
// and before PDF.js paints it again, so the page does not flash the panel
// colour.
export const artifactPdfCanvas = style({
  display: 'block',
  backgroundColor: '#ffffff',
  boxShadow: 'var(--shadow-small)',
})
