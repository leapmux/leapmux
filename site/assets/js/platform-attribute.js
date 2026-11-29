// Writes the platform of the visitor to <html data-lm-platform="...">.
//
// layouts/_partials/custom/head-end.html inlines this script into the <head>
// of each page that offers a download. It therefore runs before the first
// paint, and the stylesheet shows the download link of that platform with no
// flash of the general link (see the .lm-download rules in assets/css/download.css).
import { detectPlatform, navigatorHints } from './lib/platform.mjs';

document.documentElement.dataset.lmPlatform = detectPlatform(navigatorHints(navigator));
