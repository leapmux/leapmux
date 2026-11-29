// The choice between the two sizes of a clip (see _partials/theme-video.html).
//
// scripts/site-clip-source.test.mjs tests this module. assets/js/site-media.js
// is its one consumer in the browser.

/**
 * Choose the clip that an element loads.
 *
 * The small clip holds `smallWidth` pixels in a row, and the large one holds
 * twice as many. The element shows `cssWidth` CSS pixels at `devicePixelRatio`.
 * The element gets the small clip when it shows at most as many pixels as that
 * clip holds, and the large clip otherwise. A part of one device pixel does
 * not count, because a layout width is seldom a whole number.
 *
 * The rule has no tolerance on purpose, for two measured reasons (Chromium,
 * PSNR against an ideal scaling of the lossless frame):
 * - A small clip that the browser enlarges by an eighth loses 4 dB against
 *   the large clip, and the text of a pane then looks blurred.
 * - A large clip that the browser reduces to the width of a phone or of a
 *   plain screen is no sharper than the small clip, and it is twice as heavy.
 *
 * A value that is absent or no number gives the small clip: the script must
 * never load the heavy file by mistake.
 */
export function chooseClipSource({ small, large, smallWidth, cssWidth, devicePixelRatio }) {
  if (!large) return small;
  const clipWidth = Number(smallWidth);
  const shownWidth = Math.floor(Number(cssWidth) * (Number(devicePixelRatio) || 1));
  if (!(clipWidth > 0) || !(shownWidth > 0)) return small;
  return shownWidth > clipWidth ? large : small;
}
