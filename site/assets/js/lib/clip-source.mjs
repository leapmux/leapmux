// The choice between the two sizes of a clip (see _partials/theme-video.html).
//
// scripts/site-clip-source.test.mjs tests this module. assets/js/site-media.js
// is its one consumer in the browser.

/**
 * How much wider than the small clip the element must be, in device pixels,
 * before the large clip is worth its weight. A small clip that the browser
 * enlarges by a fifth still looks sharp.
 */
export const LARGE_CLIP_THRESHOLD = 1.2;

/**
 * Choose the clip that an element loads.
 *
 * The small clip holds `smallWidth` pixels in a row, and the large one holds
 * twice as many. The element shows `cssWidth` CSS pixels at `devicePixelRatio`.
 * The large clip is the answer only on a wide element of a dense screen. A
 * phone and a screen of ordinary density get the small clip, which is less
 * than half as heavy.
 *
 * A value that is absent or no number gives the small clip: the script must
 * never load the heavy file by mistake.
 */
export function chooseClipSource({ small, large, smallWidth, cssWidth, devicePixelRatio }) {
  if (!large) return small;
  const clipWidth = Number(smallWidth);
  const shownWidth = Number(cssWidth) * (Number(devicePixelRatio) || 1);
  if (!(clipWidth > 0) || !(shownWidth > 0)) return small;
  return shownWidth > clipWidth * LARGE_CLIP_THRESHOLD ? large : small;
}
