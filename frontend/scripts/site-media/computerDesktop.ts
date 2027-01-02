/**
 * The invented desktop of the Computer tab screenshots: a small billing app on an empty desktop, in
 * a light and a dark look. Chromium draws it, and `leapmux-computer-use --fake-scene` shows it, so no
 * capture contains a real desktop.
 */

import type { Browser } from '@playwright/test'
import { execFile } from 'node:child_process'
import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { promisify } from 'node:util'

interface Box {
  x: number
  y: number
  width: number
  height: number
}

/** The desktop that the fake companion reports, in its own units. */
export const DESKTOP = { width: 1280, height: 800 } as const
/** The size of the page that draws it. It is smaller, so the text stays readable when a page of the site shows the picture. */
const PAGE = { width: 1024, height: 640 } as const
const UNITS_PER_PX = DESKTOP.width / PAGE.width
const PICTURE_SCALE = 2
/** The size of a picture of a recording. */
const VIDEO = { width: 1280, height: 800 } as const

/** The boxes that both the page and `scene.json` use, in CSS pixels of the page. */
const WINDOW: Box = { x: 32, y: 46, width: 960, height: 562 }
const EXPORT_BUTTON: Box = { x: 218, y: 136, width: 116, height: 34 }
const SEARCH_FIELD: Box = { x: 346, y: 136, width: 240, height: 34 }
const MESSAGE: Box = { x: 712, y: 532, width: 264, height: 60 }

const INVOICES = [
  ['2026-118', 'Northwind Traders', 'Dec 4', '$4,210.00', 'Paid'],
  ['2026-119', 'Blue Harbor Cafe', 'Dec 6', '$860.50', 'Paid'],
  ['2026-120', 'Juniper Studio', 'Dec 9', '$2,340.00', 'Open'],
  ['2026-121', 'Maple Street Books', 'Dec 12', '$415.90', 'Paid'],
  ['2026-122', 'Granite Works', 'Dec 15', '$7,980.00', 'Open'],
  ['2026-123', 'Sunrise Dental', 'Dec 18', '$1,120.00', 'Paid'],
  ['2026-124', 'Cedar Outdoor', 'Dec 21', '$3,655.25', 'Open'],
  ['2026-125', 'Lakeview School', 'Dec 27', '$980.00', 'Paid'],
] as const

export type ComputerSceneTheme = 'light' | 'dark'

const COLORS: Readonly<Record<ComputerSceneTheme, string>> = {
  light: `
    --wall: linear-gradient(160deg, #35506b, #6f8fa3 60%, #c3cfc9); --menu: rgb(20 28 38 / 72%); --menu-ink: #eef3f6;
    --ink: #1d2530; --window: #fff; --title: #eef1f4; --line: #d9dee4; --row: #e9edf1; --dot: #c4ccd4;
    --side: #f6f8fa; --side-ink: #46535f; --on: #dfe9f5; --on-ink: #174a84; --button: #1f63b0; --field: #c9d1d9; --muted: #62707d;
    --paid: #e3f3e6; --paid-ink: #1e6b31; --open: #fdeedb; --open-ink: #8b5200; --message: #15202b; --message-line: #15202b;`,
  dark: `
    --wall: linear-gradient(160deg, #0c151e, #182938 60%, #2a3d43); --menu: rgb(7 11 16 / 82%); --menu-ink: #dbe4ea;
    --ink: #e3e9ee; --window: #1a2027; --title: #232a33; --line: #333d48; --row: #2a333d; --dot: #4b5662;
    --side: #1e252d; --side-ink: #aab6c1; --on: #27405c; --on-ink: #a3ccf7; --button: #2f7bd0; --field: #3c4753; --muted: #98a5b2;
    --paid: #1a3b2a; --paid-ink: #92d8ab; --open: #473112; --open-ink: #f3c47f; --message: #2e3844; --message-line: #465260;`,
}

function at({ x, y, width, height }: Box): string {
  return `position: absolute; left: ${x}px; top: ${y}px; width: ${width}px; height: ${height}px;`
}

/** The desktop, with the message of a finished export when `isExported` is true. */
function desktopHtml(theme: ComputerSceneTheme, isExported: boolean): string {
  const rows = INVOICES.map(([number, customer, due, amount, status]) =>
    `<tr><td>${number}<td>${customer}<td>${due}<td>${amount}<td><span class="${status.toLowerCase()}">${status}</span>`).join('')
  return `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<style>
  :root { ${COLORS[theme]} }
  * { box-sizing: border-box; margin: 0; }
  body { width: ${PAGE.width}px; height: ${PAGE.height}px; overflow: hidden; font: 14px/1.4 -apple-system, system-ui, sans-serif; color: var(--ink); background: var(--wall); }
  .menu { display: flex; align-items: center; gap: 20px; height: 28px; padding: 0 14px; font-size: 13px; color: var(--menu-ink); background: var(--menu); }
  .menu :last-child { margin-left: auto; }
  .window { ${at(WINDOW)} overflow: hidden; background: var(--window); border-radius: 10px; box-shadow: 0 16px 44px rgb(0 0 0 / 40%); }
  .title { display: flex; align-items: center; justify-content: center; height: 38px; font-weight: 600; background: var(--title); border-bottom: 1px solid var(--line); }
  .dots { position: absolute; left: 14px; display: flex; gap: 8px; }
  .dots i { width: 11px; height: 11px; border-radius: 50%; background: var(--dot); }
  .side { position: absolute; top: 38px; bottom: 0; width: 162px; padding: 14px 10px; color: var(--side-ink); background: var(--side); border-right: 1px solid var(--line); }
  .side div { padding: 7px 10px; margin-bottom: 3px; border-radius: 6px; }
  .side .on { font-weight: 600; color: var(--on-ink); background: var(--on); }
  h1 { position: absolute; left: 218px; top: 96px; font-size: 21px; line-height: 30px; }
  .button { ${at(EXPORT_BUTTON)} display: grid; place-items: center; font-weight: 600; color: #fff; background: var(--button); border-radius: 7px; }
  .search { ${at(SEARCH_FIELD)} padding: 6px 11px; color: var(--muted); border: 1px solid var(--field); border-radius: 7px; }
  table { position: absolute; left: 218px; top: 184px; width: 750px; border-collapse: collapse; }
  th { padding: 8px; font-size: 13px; text-align: left; color: var(--muted); border-bottom: 2px solid var(--line); }
  td { padding: 11px 8px; border-bottom: 1px solid var(--row); }
  :is(th, td):nth-child(4) { text-align: right; }
  td span { padding: 2px 9px; font-size: 13px; color: var(--paid-ink); background: var(--paid); border-radius: 99px; }
  td .open { color: var(--open-ink); background: var(--open); }
  .message { ${at(MESSAGE)} padding: 10px 14px; color: #fff; background: var(--message); border: 1px solid var(--message-line); border-radius: 9px; box-shadow: 0 8px 24px rgb(0 0 0 / 35%); }
  .message b { display: block; }
  .message span { font-size: 13px; color: #b9c6d1; }
</style>
<div class="menu"><b>Billing</b><span>File</span><span>Edit</span><span>View</span><span>Window</span><span>Sat 9:41</span></div>
<div class="window">
  <div class="title"><div class="dots"><i></i><i></i><i></i></div>Invoices — Billing</div>
  <div class="side"><div>Overview</div><div class="on">Invoices</div><div>Customers</div><div>Reports</div><div>Settings</div></div>
</div>
<h1>Invoices, December 2026</h1>
<div class="button">Export CSV</div>
<div class="search">Search invoices</div>
<table><tr><th>Number<th>Customer<th>Due<th>Amount<th>Status</tr>${rows}</table>
${isExported ? '<div class="message"><b>Export finished</b><span>invoices-december.csv, 8 rows</span></div>' : ''}`
}

function inDesktopUnits({ x, y, width, height }: Box): Box {
  return { x: x * UNITS_PER_PX, y: y * UNITS_PER_PX, width: width * UNITS_PER_PX, height: height * UNITS_PER_PX }
}

/** The center of the button **Export CSV**, in the units of the desktop. */
export const EXPORT_BUTTON_CENTER = {
  x: (EXPORT_BUTTON.x + EXPORT_BUTTON.width / 2) * UNITS_PER_PX,
  y: (EXPORT_BUTTON.y + EXPORT_BUTTON.height / 2) * UNITS_PER_PX,
} as const

/** Write the folder that `leapmux-computer-use --fake-scene` reads. */
export async function writeComputerScene(
  browser: Browser,
  dir: string,
  theme: ComputerSceneTheme,
  { accessibilityGranted = true }: { accessibilityGranted?: boolean } = {},
): Promise<void> {
  const page = await browser.newPage({ viewport: PAGE, deviceScaleFactor: PICTURE_SCALE })
  try {
    for (const [name, isExported] of [['before', false], ['after', true]] as const) {
      await page.setContent(desktopHtml(theme, isExported))
      const picture = join(dir, `${name}.jpg`)
      await page.screenshot({ path: picture, type: 'jpeg', quality: 95 })
      // One key frame of the profile that each browser can decode.
      await promisify(execFile)('ffmpeg', [
        ...['-v', 'error', '-y', '-i', picture, '-vf', `scale=${VIDEO.width}:${VIDEO.height}`, '-frames:v', '1'],
        ...['-c:v', 'libx264', '-profile:v', 'baseline', '-level', '3.2', '-pix_fmt', 'yuv420p', '-crf', '14', join(dir, `${name}.h264`)],
      ])
    }
  }
  finally {
    await page.close()
  }
  await writeFile(join(dir, 'scene.json'), JSON.stringify({
    app_id: 'com.example.billing',
    app_name: 'Billing',
    title: 'Invoices — Billing',
    window: inDesktopUnits(WINDOW),
    elements: [
      { role: 'button', name: 'Export CSV', bounds: inDesktopUnits(EXPORT_BUTTON) },
      { role: 'text_field', name: 'Search invoices', bounds: inDesktopUnits(SEARCH_FIELD) },
    ],
    change: inDesktopUnits(MESSAGE),
    picture: { width: PAGE.width * PICTURE_SCALE, height: PAGE.height * PICTURE_SCALE },
    video: VIDEO,
    accessibility_granted: accessibilityGranted,
  }, undefined, 2))
}
