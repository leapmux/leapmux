// A property that a WebView reads and that csstype does not list.
import 'csstype'

declare module 'csstype' {
  interface Properties {
    /** Whether a press on the element moves the window. Chromium WebViews read it. */
    WebkitAppRegion?: 'drag' | 'no-drag'
  }
}
