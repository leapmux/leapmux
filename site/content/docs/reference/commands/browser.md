---
title: "Browser"
description: "Reference for leapmux browser commands: open, read, and act on web pages in browser tabs."
type: docs
weight: 3
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

[Browser Tabs](/docs/workspace/browser/) explains the tab in the app, and how you take control and hand it back. [Let an Agent Use the Browser](/docs/cli/agent-browser/) shows how an agent uses these commands. They take the [flags of every command](/docs/reference/commands/#flags-of-every-command), but refuse `--hub` inside a tab in LeapMux, because they act as that tab.

## `leapmux browser`

Open, read, and act on web pages in browser tabs that a Worker runs.

Aliases: `br`.

### `leapmux browser open`

Open a web page in your browser tab, or in a new browser tab.

Inside a LeapMux tab, open with a URL uses the newest browser tab that this tab owns or is bound to. If there is none, it creates one. Use `--tab` to target an existing browser tab explicitly. The `--new`, `--after`, `--tile`, `--network`, and `--profile` flags create a new tab. A profile keeps cookies and site storage on the Worker that runs the browser.

With no destination, the new tab follows the calling tab in manual order when possible. It goes last if it runs on another Worker or cannot inherit the calling tab's directory. Use `--after` to choose a reference tab. Use `--tile` to choose another tile in the same workspace, including one in a floating window. Outside a LeapMux tab, give `--tab` to navigate an existing tab, or `--after` or `--tile` to create one. Open prints the new tab's id. It opens in the background unless you pass `--focus`. It runs on this tab's Worker or on `--worker`, and reaches that Worker's network unless you pass `--network`.

A browser on another Worker uses that Worker's IP address and reaches its machine's servers at localhost: run it on the Desktop's local Worker to browse with your own IP address. Pass `--tab` to route later commands to the tab's Worker, or use `--worker` to select where the CLI looks for the default tab. With `--network`, the browser runs on its Worker and every connection of its pages leaves from the `--network` Worker, so a page at localhost is a server on that Worker's machine.

_Mutates state._

```text
leapmux browser open [url] [flags]
```

| Argument | Description |
|---|---|
| `[url]` | An http or https URL, or "about:blank". Omit it with a creation flag such as `--new` or `--tile` to open a blank page. |

| Flag | Description |
|---|---|
| `--new` | open a new browser tab even when you have one |
| `--focus` | reveal and focus the browser tab in open LeapMux windows |
| `--after string` | when open creates a browser tab, put it after this tab in manual workspace order. Pinned tabs stay first |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--network string` | open a new browser tab whose connections leave from this Worker: an id, a unique id prefix, "name:&lt;name&gt;", or "self" (implies `--new`; default: the Worker that runs the browser) |
| `--profile string` | use a persistent profile on the browser Worker by ID or name (implies `--new`) |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser open http://localhost:5173

# Open a second browser tab beside the first one.
leapmux browser open --new http://localhost:5173/admin

# Split the calling tile to the right and open the page in the new tile.
right_tile=$(leapmux tile split self -q)
leapmux browser open --tile "$right_tile" http://localhost:5173

# Run the browser on this tab's Worker, and reach the app on the Worker build-box.
leapmux browser open --network name:build-box http://localhost:5173
```

### `leapmux browser list`

List your account's browser tabs on a Worker.

Inside a LeapMux tab, the list defaults to this tab's Worker. Use `--worker` to list the browser tabs of another Worker.

_Aliases: `ls`._

```text
leapmux browser list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser list
```

### `leapmux browser close`

Close a browser tab and its browser session.

The close runs as `leapmux tab close` does: the Worker checks the close first, then the Hub removes the tab, then the Worker closes the session and deletes its files. Without `--tab`, close selects the newest browser tab that your tab owns or is bound to. An agent may close a browser tab under agent control.

A browser tab can be the last tab of a worktree. The command then needs `--worktree`, as `leapmux tab close` does. `--worktree` discard deletes the worktree and its branch. The command refuses a branch with commits that no other local branch, no tag, and no remote-tracking ref holds, and a worktree with uncommitted changes. `--force` deletes both also in these cases.

_Aliases: `rm` · Mutates state._

```text
leapmux browser close [flags]
```

| Flag | Description |
|---|---|
| `--worktree string` | what happens to the git worktree when this is its last tab; required in that case; discard deletes the worktree and its branch (one of: keep, push, discard) |
| `--force` | with `--worktree` discard, delete the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser close

# Close one browser tab of several.
leapmux browser close --tab 4cbb3f34
```

### `leapmux browser page`

Open, list, select, and close the pages of a browser tab.

#### `leapmux browser page new`

Open a new page in a browser tab. `--expect-url` checks the existing page given by `--page`, or the active page by default.

_Mutates state._

```text
leapmux browser page new [url] [flags]
```

| Argument | Description |
|---|---|
| `[url]` | An http or https URL, or "about:blank" (default: "about:blank"). |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser page new http://localhost:5173/settings
```

#### `leapmux browser page list`

List the pages of a browser tab, with the active page marked.

```text
leapmux browser page list [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser page list
```

#### `leapmux browser page select`

Make a page the active page of its browser tab. `--expect-url` checks the positional page. If you give `--page`, its id must match the positional page.

_Mutates state._

```text
leapmux browser page select <page> [flags]
```

| Argument | Description |
|---|---|
| `<page>` | A page id of the browser tab, such as "p2". |

| Flag | Description |
|---|---|
| `--page string` | page id matching the positional argument |

_Common: `--tab`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser page select p2
```

#### `leapmux browser page close`

Close a page of a browser tab. `--expect-url` checks the positional page. If you give `--page`, its id must match the positional page.

_Mutates state._

```text
leapmux browser page close <page> [flags]
```

| Argument | Description |
|---|---|
| `<page>` | A page id of the browser tab, such as "p2". |

| Flag | Description |
|---|---|
| `--page string` | page id matching the positional argument |

_Common: `--tab`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser page close p2
```

### `leapmux browser devservers`

List the local servers on a Worker: the TCP ports from 1024 up that listen on a loopback or wildcard address, each with its URL and the agent or terminal tab whose processes listen on it. The list leaves out the servers of the Worker itself and of its browsers.

Inside a LeapMux tab, the list holds the servers of this tab's Worker; a browser tab on that Worker reaches each one at its URL. Outside a tab, the list holds the servers of the selected Worker. The owner comes from the process tree of each tab, so it is a hint: a server whose process left that tree, as a daemon does, shows no owner.

```text
leapmux browser devservers [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser devservers
```

### `leapmux browser profile`

Manage persistent browser profiles on a Worker.

#### `leapmux browser profile list`

List browser profiles on a Worker.

```text
leapmux browser profile list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser profile list
```

#### `leapmux browser profile create`

Create a persistent browser profile.

_Aliases: `new` · Mutates state._

```text
leapmux browser profile create <name> [flags]
```

| Argument | Description |
|---|---|
| `<name>` | The name to show in the profile picker. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser profile create Staging
```

#### `leapmux browser profile rename`

Rename a persistent browser profile.

_Mutates state._

```text
leapmux browser profile rename <profile> <name> [flags]
```

| Argument | Description |
|---|---|
| `<profile>` | The profile ID or current name. |
| `<name>` | The new profile name. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser profile rename Staging QA
```

#### `leapmux browser profile delete`

Delete an idle profile and its saved browser data.

_Mutates state._

```text
leapmux browser profile delete <profile> [flags]
```

| Argument | Description |
|---|---|
| `<profile>` | The profile ID or name. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser profile delete Staging
```

### `leapmux browser goto`

Navigate the page to a URL.

_Mutates state._

```text
leapmux browser goto <url> [flags]
```

| Argument | Description |
|---|---|
| `<url>` | An http or https URL, or "about:blank". |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser goto http://localhost:5173/settings
```

### `leapmux browser back`

Go back one page in the history of the page.

_Mutates state._

```text
leapmux browser back [flags]
```

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser back
```

### `leapmux browser forward`

Go forward one page in the history of the page.

_Mutates state._

```text
leapmux browser forward [flags]
```

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser forward
```

### `leapmux browser reload`

Reload the page.

_Mutates state._

```text
leapmux browser reload [flags]
```

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser reload
```

### `leapmux browser snapshot`

Print the page as a text outline of its accessibility tree, with a ref such as e5 for each element to act on.

A ref stays valid until its frame navigates; then run snapshot again. A truncated snapshot ends with a line that says how to narrow it: `--interactive` keeps the interactive elements, `--ref` limits it to a subtree, and `--depth` limits its depth.

_Does not support `-q` / `--quiet`._

```text
leapmux browser snapshot [flags]
```

| Flag | Description |
|---|---|
| `-i, --interactive` | keep only the interactive elements and the named elements around them |
| `--ref string` | print only the subtree of this ref |
| `--depth int` | maximum depth of the outline; 0 has no limit |
| `--max-chars int` | maximum size of the outline in characters; 0 selects 20000, and the Worker allows at most 100000 |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser snapshot -i

# Print only the form that ref e12 starts.
leapmux browser snapshot --ref e12 --depth 3
```

### `leapmux browser find`

Find elements whose accessible name or text holds a text, with their refs.

```text
leapmux browser find <text> [flags]
```

| Argument | Description |
|---|---|
| `<text>` | A case-insensitive part of the accessible name or the text of the element. |

| Flag | Description |
|---|---|
| `--role string` | keep only the elements of this ARIA role, such as button or link |
| `--limit int` | maximum number of elements; 0 selects 20, and the Worker allows at most 100 |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser find "Sign in"

# Find only buttons.
leapmux browser find save --role button
```

### `leapmux browser get`

Read the text, the value, an attribute, or the box of an element, or the selected text.

#### `leapmux browser get text`

Print the text of an element.

_Does not support `-q` / `--quiet`._

```text
leapmux browser get text <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser get text e5
```

#### `leapmux browser get value`

Print the value of a field.

_Does not support `-q` / `--quiet`._

```text
leapmux browser get value <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser get value e3
```

#### `leapmux browser get attr`

Print an attribute of an element.

_Does not support `-q` / `--quiet`._

```text
leapmux browser get attr <name> <ref> [flags]
```

| Argument | Description |
|---|---|
| `<name>` | The name of the attribute, such as href. |

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser get attr href e7
```

#### `leapmux browser get box`

Print the box of an element in CSS pixels of the viewport.

_Does not support `-q` / `--quiet`._

```text
leapmux browser get box <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser get box e5
```

#### `leapmux browser get selection`

Print the text that the page selects.

_Does not support `-q` / `--quiet`._

```text
leapmux browser get selection [flags]
```

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser get selection
```

### `leapmux browser is`

Print whether an element is visible, enabled, or checked.

#### `leapmux browser is visible`

Print whether an element is visible.

_Does not support `-q` / `--quiet`._

```text
leapmux browser is visible <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser is visible e5
```

#### `leapmux browser is enabled`

Print whether an element is enabled.

_Does not support `-q` / `--quiet`._

```text
leapmux browser is enabled <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser is enabled e5
```

#### `leapmux browser is checked`

Print whether a checkbox or a radio button is checked.

_Does not support `-q` / `--quiet`._

```text
leapmux browser is checked <ref> [flags]
```

_Common: `<ref>`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser is checked e4
```

### `leapmux browser screenshot`

Save an image of the viewport, the whole page, or an element to a file, and print its path.

Without `--out`, the file goes to .leapmux/tmp/browser/ under the top level of the git repository of the current directory, or under the current directory outside a repository. LeapMux adds .leapmux/tmp/ to .git/info/exclude.

```text
leapmux browser screenshot [ref] [flags]
```

| Argument | Description |
|---|---|
| `[ref]` | The element to clip the image to (default: the viewport). A ref from a snapshot, such as "e5" or "@e5". |

| Flag | Description |
|---|---|
| `--full-page` | capture the whole page, not only the viewport |
| `--jpeg` | save a JPEG instead of a PNG |
| `--quality int` | JPEG quality from 1 to 100 (default: 80) |
| `--max-width int` | scale the image down to at most this width in pixels; 0 selects 1568 |
| `--out string` | file to write (default: a new file in .leapmux/tmp/browser/) |
| `--viewports string` | comma-separated WxH viewports to capture as a responsive matrix report (with `--publish` or `--revise`; e.g. 1440x900,390x844) |

_Common: `--publish`, `--revise`, `--title`, `--summary`, `--request-id`, `--fork`, `--no-card`, `--group`, `--group-path`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser screenshot

# Save the whole page as a JPEG to a chosen file.
leapmux browser screenshot --full-page --jpeg --out page.jpg
```

### `leapmux browser report`

Capture a self-contained diagnostic Markdown report from the browser tab: summary metrics, an optional screenshot, and Console, Network (sanitized metadata only), and Activity tables without advancing console or network read cursors.

Pass `--publish` to create a new Markdown artifact or `--revise` &lt;artifactId&gt; to add a new revision of an existing Markdown artifact.

_Mutates state._

```text
leapmux browser report [flags]
```

| Flag | Description |
|---|---|
| `--no-screenshot` | omit the page screenshot from the diagnostic report |
| `--full-page` | capture a full-page screenshot instead of the viewport |
| `--failed-only` | include only failed network requests (status &gt;= 400 or network error) |
| `--min-console-level string` | minimum console level to include (one of: debug, info, warning, error) |

_Common: `--publish`, `--revise`, `--title`, `--summary`, `--request-id`, `--fork`, `--no-card`, `--group`, `--group-path`, `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser report --publish

# Include only failed network requests and errors with a full-page screenshot.
leapmux browser report --publish --full-page --failed-only --min-console-level error
```

### `leapmux browser console`

Print the console messages of the page that you have not read yet.

_Does not support `-q` / `--quiet`._

```text
leapmux browser console [flags]
```

| Flag | Description |
|---|---|
| `--level string` | skip the messages below this level (one of: debug, info, warning, error) |
| `--all` | print the messages already read too |
| `--limit int` | maximum number of messages; 0 selects 100, and the Worker allows at most 500 |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser console

# Print every error, the ones already read included.
leapmux browser console --level error --all
```

### `leapmux browser network`

List the requests of the page that you have not read yet.

```text
leapmux browser network [flags]
```

| Flag | Description |
|---|---|
| `--url string` | keep only the requests whose URL holds this text |
| `--failed` | keep only the requests that failed |
| `--all` | list the requests already read too |
| `--limit int` | maximum number of requests; 0 selects 100, and the Worker allows at most 1000 |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser network

# List the failed requests to an API.
leapmux browser network --url /api/ --failed --all
```

#### `leapmux browser network show`

Show one request with its headers, and with `--bodies` save its bodies to files.

The values of Cookie, Set-Cookie, Authorization, and Proxy-Authorization read "[redacted]". Without `--out-dir`, the bodies go to .leapmux/tmp/browser/ as screenshot states.

_Does not support `-q` / `--quiet`._

```text
leapmux browser network show <request-id> [flags]
```

| Argument | Description |
|---|---|
| `<request-id>` | The id of a request, from `leapmux browser network`. |

| Flag | Description |
|---|---|
| `--bodies` | save the request body and the response body to files |
| `--max-body-bytes int` | maximum size of each body in bytes; 0 selects 65536, and the Worker allows at most 4194304 |
| `--out-dir string` | directory of the body files (default: .leapmux/tmp/browser/) |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser network show 1234.56 --bodies
```

### `leapmux browser picks`

Print the elements that the user picked in a browser tab.

When the user turns on Select element in a browser tab and clicks an element, the browser tab records a pick, and the user can send it to an agent with a note. That message holds a leapmux-browser-pick block. picks prints the same block for each pick of the browser tab, sent or not: the element's ref, its locator, its source file when the page exposes one, and more. The ref stays valid in that browser tab until its frame navigates.

picks prints the picks that you have not read yet; `--all` prints the picks already read too. The browser tab keeps its last 50 picks. With `--save-crops`, picks saves the image of each element to .leapmux/tmp/browser/, as screenshot does, and prints its path.

To print the text that the page selects, run `leapmux browser get selection`.

```text
leapmux browser picks [flags]
```

| Flag | Description |
|---|---|
| `--all` | print the picks already read too |
| `--limit int` | maximum number of picks; 0 selects 10, and the Worker allows at most 50 |
| `--save-crops` | save the image of each element to a new file in .leapmux/tmp/browser/ and print its path |

**Artifact**

| Flag | Description |
|---|---|
| `--publish-crop string` | publish the image crop of this pick ID as an artifact |
| `--revise string` | publish the crop as a new revision of this artifact ID (with `--publish-crop`) |
| `--title string` | title for the published artifact (with `--publish-crop`) |
| `--summary string` | short description for the published artifact (with `--publish-crop`) |
| `--request-id string` | publication request ID for idempotent retries (with `--publish-crop`) |
| `--no-card` | publish without a card in the chat (with `--publish-crop`) |
| `--group string` | full ID of the artifact group that receives the new artifact (with `--publish-crop`) |

_Common: `--fork`, `--group-path`, `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser picks

# Print at most three picks, the ones already read included, and save the image of each element.
leapmux browser picks --all --limit 3 --save-crops
```

### `leapmux browser log`

Print the activity log of a browser tab, oldest first: each action that an agent ran in the tab, with its time, the agent, the verb, the site, the element, and the result, a refusal included. The browser tab keeps its newest 1000 entries until it closes, and the user sees the same log in the tab.

_Does not support `-q` / `--quiet`._

```text
leapmux browser log [flags]
```

| Flag | Description |
|---|---|
| `--limit int` | maximum number of entries, the newest ones; 0 selects 50, and the Worker allows at most 1000 |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser log

# Print the newest 10 entries.
leapmux browser log --limit 10
```

### `leapmux browser downloads`

List the files that the pages of a browser tab downloaded, oldest first, and with `--save`, save one of them to a file and print its path.

The Worker keeps the downloads of a browser tab until the tab closes. Without `--out`, `--save` writes a new file to .leapmux/tmp/browser/, as screenshot does. A download in progress cannot be saved yet; `--save` then exits with code 5.

```text
leapmux browser downloads [flags]
```

| Flag | Description |
|---|---|
| `--save string` | save the download with this id to a file, and print its path |
| `--out string` | file to write with `--save` (default: a new file in .leapmux/tmp/browser/) |

_Common: `--publish`, `--revise`, `--title`, `--summary`, `--request-id`, `--fork`, `--no-card`, `--group`, `--group-path`, `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser downloads

# Save a download to a chosen file.
leapmux browser downloads --save k3j9x2m4p8q1w7z5 --out report.pdf
```

### `leapmux browser click`

Click an element.

_Mutates state._

```text
leapmux browser click <loc> [flags]
```

| Flag | Description |
|---|---|
| `--button string` | mouse button to press (one of: left, middle, right; default: left) |

_Common: `<loc>`, `--modifiers`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser click e5
```

### `leapmux browser dblclick`

Double-click an element.

_Mutates state._

```text
leapmux browser dblclick <loc> [flags]
```

| Flag | Description |
|---|---|
| `--button string` | mouse button to press (one of: left, middle, right; default: left) |

_Common: `<loc>`, `--modifiers`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser dblclick e5
```

### `leapmux browser hover`

Move the pointer over an element.

_Mutates state._

```text
leapmux browser hover <loc> [flags]
```

_Common: `<loc>`, `--modifiers`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser hover css=nav.menu
```

### `leapmux browser fill`

Replace the text of a field.

fill focuses the element, selects its content, and inserts the text, so an empty text clears the field. With `--stdin`, it reads the text from standard input, exactly as given, instead of from the argument.

_Mutates state._

```text
leapmux browser fill <loc> [text] [flags]
```

| Argument | Description |
|---|---|
| `[text]` | The text of the field; an empty text clears it. Leave it out with `--stdin`. |

| Flag | Description |
|---|---|
| `--stdin` | read the text from standard input |

_Common: `<loc>`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser fill e3 "ada@example.com"

# Fill a text area with the content of a file.
leapmux browser fill e7 --stdin < notes.txt
```

### `leapmux browser type`

Type text key by key into the focused element, or into an element.

_Mutates state._

```text
leapmux browser type <text> [flags]
```

| Argument | Description |
|---|---|
| `<text>` | The text to type. |

| Flag | Description |
|---|---|
| `--into string` | element to focus first: a ref, "css=&lt;selector&gt;", or "&lt;x&gt;,&lt;y&gt;" (default: the focused element) |
| `--delay-ms int` | pause between keys in milliseconds; 0 types at once |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser type "hello world" --into e3
```

### `leapmux browser press`

Press a key or a key chord on the focused element, or on an element.

_Mutates state._

```text
leapmux browser press <keys> [flags]
```

| Argument | Description |
|---|---|
| `<keys>` | One key or a chord, such as "Enter", "Control+A", "Shift+Tab", or "Meta+K". |

| Flag | Description |
|---|---|
| `--on string` | element to focus first: a ref, "css=&lt;selector&gt;", or "&lt;x&gt;,&lt;y&gt;" (default: the focused element) |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser press Enter

# Select all the text of a field.
leapmux browser press Control+A --on e3
```

### `leapmux browser select`

Select options of a &lt;select&gt; element by value or label.

_Mutates state._

```text
leapmux browser select <loc> <value>... [flags]
```

| Argument | Description |
|---|---|
| `<value>...` | The value or the label of an option; give several for a multiple select. |

_Common: `<loc>`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser select e9 dark
```

### `leapmux browser check`

Check a checkbox or a radio button.

_Mutates state._

```text
leapmux browser check <loc> [flags]
```

_Common: `<loc>`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser check e4
```

### `leapmux browser uncheck`

Clear a checkbox.

_Mutates state._

```text
leapmux browser uncheck <loc> [flags]
```

_Common: `<loc>`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser uncheck e4
```

### `leapmux browser scroll`

Scroll the page, or the element under a locator.

_Mutates state._

```text
leapmux browser scroll [loc] [flags]
```

| Argument | Description |
|---|---|
| `[loc]` | The element to scroll over (default: the center of the viewport). Give a snapshot ref such as "e5" or "@e5", "css=&lt;selector&gt;" for the first match of a CSS selector in the main frame, or "&lt;x&gt;,&lt;y&gt;" for a point in CSS pixels of the viewport. |

| Flag | Description |
|---|---|
| `--dx number` | pixels to scroll right; a negative value scrolls left |
| `--dy number` | pixels to scroll down; a negative value scrolls up (default: 600 when neither `--dx` nor `--dy` is given) |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser scroll

# Scroll a list up by 300 pixels.
leapmux browser scroll e12 --dy -300
```

### `leapmux browser drag`

Drag an element and drop it on another element or point.

_Mutates state._

```text
leapmux browser drag <from> <to> [flags]
```

| Argument | Description |
|---|---|
| `<from>` | The element to drag. Give a snapshot ref such as "e5" or "@e5", "css=&lt;selector&gt;" for the first match of a CSS selector in the main frame, or "&lt;x&gt;,&lt;y&gt;" for a point in CSS pixels of the viewport. |
| `<to>` | The element or the point to drop it on. Give a snapshot ref such as "e5" or "@e5", "css=&lt;selector&gt;" for the first match of a CSS selector in the main frame, or "&lt;x&gt;,&lt;y&gt;" for a point in CSS pixels of the viewport. |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser drag e14 e20
```

### `leapmux browser upload`

Give files to a file input.

The paths are files on the Worker that hosts the browser. An agent can upload only when it runs on that Worker, and only from its working directory. Inside a LeapMux tab, a relative path starts at the current directory. Outside a tab, give absolute paths on the Worker's filesystem.

_Mutates state._

```text
leapmux browser upload <loc> <path>... [flags]
```

| Argument | Description |
|---|---|
| `<path>...` | A file on the Worker that hosts the browser tab. |

_Common: `<loc>`, `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser upload e11 ./fixtures/avatar.png
```

### `leapmux browser dialog`

Answer the JavaScript dialog of the page: alert, confirm, prompt, or beforeunload.

#### `leapmux browser dialog accept`

Accept the open dialog, with the text of a prompt.

_Mutates state._

```text
leapmux browser dialog accept [flags]
```

| Flag | Description |
|---|---|
| `--text string` | the answer of a prompt dialog |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser dialog accept

# Answer a prompt.
leapmux browser dialog accept --text "Ada"
```

#### `leapmux browser dialog dismiss`

Dismiss the open dialog.

_Mutates state._

```text
leapmux browser dialog dismiss [flags]
```

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser dialog dismiss
```

### `leapmux browser eval`

Run a JavaScript expression in the page and print its result as JSON.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux browser eval <expression> [flags]
```

| Argument | Description |
|---|---|
| `<expression>` | A JavaScript expression. With `--on`, el is the element. |

| Flag | Description |
|---|---|
| `--on string` | element that el refers to: a ref, "css=&lt;selector&gt;", or "&lt;x&gt;,&lt;y&gt;" |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser eval document.title

# Read a property of an element.
leapmux browser eval el.validationMessage --on e3
```

### `leapmux browser viewport`

Set the size of the viewport of the browser tab.

_Mutates state._

```text
leapmux browser viewport <size> [flags]
```

| Argument | Description |
|---|---|
| `<size>` | The width and the height in CSS pixels, such as "1280x800". |

| Flag | Description |
|---|---|
| `--scale number` | device scale factor; 0 keeps the default of 1 |

_Common: `--tab`, `--page`, `--expect-url`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser viewport 390x844 --scale 3
```

### `leapmux browser handoff`

Hand a browser tab to the user with a message, such as to sign in.

handoff gives the user control and shows the message in the Browser tab. Use it for sign-ins and CAPTCHAs. Until the user hands the tab back, commands that drive the page fail with exit code 5. You can still inspect and record the page if you have access.

The network inspector redacts the values of the Cookie, Set-Cookie, Authorization, and Proxy-Authorization headers. It does not redact the bodies of requests and responses, so `leapmux browser network show --bodies` can save a password that the page sent. Do not read the bodies of a sign-in.

With `--wait`, handoff waits until the user hands the tab back, up to `--timeout`. When the timeout passes first, it exits with code 6, and the user still controls the tab; run `leapmux browser wait` with `--agent-control` to wait again.

_Mutates state._

```text
leapmux browser handoff <message> [flags]
```

| Argument | Description |
|---|---|
| `<message>` | What the user should do, such as "Sign in to GitHub, then hand the tab back". |

| Flag | Description |
|---|---|
| `--wait` | wait until the user hands the browser tab back |
| `--timeout duration` | with `--wait`, stop waiting after this long, such as 90s; at most 2m (default: 2m0s) |

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser handoff "Sign in to GitHub, then hand the tab back" --wait --timeout 2m
```

### `leapmux browser record`

Record a browser tab, and list its recordings.

#### `leapmux browser record start`

Start recording a browser tab.

The Worker stores each frame of the browser tab that differs from the frame before it, until `leapmux browser record stop`, the close of the tab, or the stop of the Worker. While LeapMux Computer Use encodes the recording as video, the recording also ends when LeapMux Computer Use ends. The user can play the recording in the browser tab, and `leapmux browser record list` lists the recordings. The recordings of a Worker share a quota: when a frame of your recording does not fit, the Worker removes a finished recording that an agent started, or else stops your recording.

_Mutates state._

```text
leapmux browser record start [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser record start
```

#### `leapmux browser record stop`

Stop the recording of a browser tab.

An agent may not stop a recording that the user started; the command then exits with code 5.

_Mutates state._

```text
leapmux browser record stop [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser record stop
```

#### `leapmux browser record list`

List the recordings of a browser tab, oldest first: the id of each one, its start, its length or that it still runs, its frames, and its size. The user plays a recording in the browser tab.

```text
leapmux browser record list [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser record list
```

### `leapmux browser window`

Show or hide the window of a browser tab on the Worker's display.

#### `leapmux browser window show`

Show the window of a browser tab's active page on the display of the Worker's machine, so the user can watch the page there. The window opens where it was when it was last hidden, and it follows the active page. While an agent controls the browser tab, the window ignores input until the user takes control.

A browser that runs without windows refuses the command with exit code 5 (see `--browser-window` in the Worker's browser options).

Only the user can show or hide the window. Run this command outside a tab, where it acts as you. Inside an agent tab or a terminal tab, the Worker refuses it with exit code 3.

_Mutates state._

```text
leapmux browser window show [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser window show --tab 4cbb3f34
```

#### `leapmux browser window hide`

Hide the shown window of a browser tab: the window is minimized, and the page keeps running.

Only the user can show or hide the window. Run this command outside a tab, where it acts as you. Inside an agent tab or a terminal tab, the Worker refuses it with exit code 3.

_Mutates state._

```text
leapmux browser window hide [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser window hide --tab 4cbb3f34
```

### `leapmux browser wait`

Wait until a condition holds on the page, or until the timeout passes.

Give exactly one condition. When the timeout passes first, wait exits with code 6. `--agent-control` waits until the user hands the browser tab back to the agents.

_Does not support `-q` / `--quiet`._

```text
leapmux browser wait [flags]
```

| Flag | Description |
|---|---|
| `--text string` | wait until the page shows this text |
| `--text-gone string` | wait until the page no longer shows this text |
| `--url string` | wait until the URL of the page holds this text |
| `--selector string` | wait until a visible element matches this CSS selector |
| `--load string` | wait until the page reaches this load state: dom is DOMContentLoaded, and idle is no request for 500 ms (one of: dom, load, idle) |
| `--agent-control` | wait until the agents control the browser tab |
| `--delay-ms int` | wait this many milliseconds |
| `--timeout duration` | stop waiting after this long, such as 90s; the Worker allows at most 2m (default: 30s) |

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser wait --text "Saved"

# Wait until the page loads and no request runs for 500 ms.
leapmux browser wait --load idle --timeout 60s

# Wait until the user hands the tab back.
leapmux browser wait --agent-control --timeout 2m
```

### `leapmux browser run`

Run browser commands from standard input, one per line, until one fails.

Each line is a browser command without `leapmux browser`, with full command names, such as: click e5. A line splits into words as a POSIX shell splits a command, with no expansion: single and double quotes group words, and a backslash escapes the next character. run skips an empty line and a line that starts with "#".

run checks every line before it runs the first one. It refuses the whole input when a line does not split, gives no browser command, or has a flag or an argument that the command does not take. Then it runs the lines in order, prints the result of each one, stops at the first line that fails, and exits with the code of that line.

Output flags such as `--json` go on run, not on a line. `--tab`, `--page`, and an explicit `--worker` on run apply to each line that takes them and does not give its own. A required positional argument overrides a batch default with the same name.

_Mutates state._

```text
leapmux browser run [flags]
```

_Common: `--tab`, `--page`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Fill a form, submit it, and wait for the result in one call.
printf '%s\n' 'fill e3 "Ada Lovelace"' 'click e5' 'wait --text Saved' | leapmux browser run
```

### `leapmux browser cdp`

Print a WebSocket URL of a CDP endpoint that exposes only your browser tab: its browser context and its pages. A CDP client attaches through it to the page that the user watches, such as Playwright with chromium.connectOverCDP(url).

The browser tab must be under agent control. The URL admits a new client for one hour. When the user takes control, the endpoint closes and disconnects its clients. Run cdp again after the user hands the tab back. The token in the URL is its only credential, so keep the URL out of logs and files.

_Mutates state._

```text
leapmux browser cdp [flags]
```

_Common: `--tab`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux browser cdp

# Keep only the URL, for a test runner.
url=$(leapmux browser cdp -q)
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<ref>` | A ref from a snapshot, such as "e5" or "@e5". |
| `<loc>` | Give a snapshot ref such as "e5" or "@e5", "css=&lt;selector&gt;" for the first match of a CSS selector in the main frame, or "&lt;x&gt;,&lt;y&gt;" for a point in CSS pixels of the viewport. |
| `--modifiers string` | modifier keys to hold, joined by "," or "+": alt, ctrl, meta, shift |

**Target**

| Argument or flag | Description |
|---|---|
| `--tab string` | browser tab: an id, a unique id prefix, "id:&lt;id&gt;", or "title:&lt;title&gt;" (default: the newest browser tab that this tab owns or is bound to) |
| `--page string` | page of the browser tab, such as "p2" (default: its active page) |
| `--expect-url string` | refuse the action unless the URL of the page starts with this prefix |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |

**Artifact**

| Argument or flag | Description |
|---|---|
| `--publish` | publish the capture as an artifact instead of writing a scratch file |
| `--revise string` | publish the capture as a new revision of this artifact ID |
| `--title string` | title for the published artifact (with `--publish` or `--revise`) |
| `--summary string` | short description for the published artifact (with `--publish` or `--revise`) |
| `--request-id string` | publication request ID for idempotent retries (with `--publish` or `--revise`) |
| `--fork` | with `--revise`, publish a new artifact that starts from that one, instead of its next version |
| `--no-card` | publish without a card in the chat (with `--publish` or `--revise`) |
| `--group string` | full ID of the artifact group that receives the new artifact (with `--publish` or `--revise`) |
| `--group-path string` | name of the new artifact inside `--group` (default: the file name) |
