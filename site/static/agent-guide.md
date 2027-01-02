# LeapMux Setup Guide for Coding Agents

You are a coding agent, and a person asks you to set up LeapMux. This guide shows you how to choose a setup, install LeapMux, start the first session, and find the cause of a setup problem.

## First, check where you run

Run `echo "${LEAPMUX_CONTROL_SOCK:-unset}"`.

- **It prints `unset`:** You run outside LeapMux. Follow this guide.
- **It prints a path:** You already run in a tab in LeapMux, so LeapMux is installed. Do not install it again. Run `leapmux guide` to learn how to control tabs, agents, terminals, and worktrees.

## What LeapMux is

LeapMux runs many coding agents side by side, such as Claude Code, Codex, and OpenCode. The person sees them in a desktop app or in a web browser. Each agent can work in its own git worktree and branch.

LeapMux installs no coding agent and has no subscription. It runs the agents that the person installed and signed in to.

Three words occur in the commands and in the docs:

- **Worker:** the program that runs agents, terminals, and git on one machine. The conversations stay on that machine.
- **Hub:** the server that signs people in, keeps the workspaces and layouts, and passes encrypted messages between the app and the Workers.
- **Frontend:** the app that the person sees.

In solo mode, one Hub and one Worker run together on one computer, and nobody sets them up.

## Step 1: Choose a setup

Ask the person these two questions:

1. On which machine is the code: on this computer, or on another machine?
2. Does anybody else need access?

Then choose one row:

| Situation | Setup | Continue with |
| --- | --- | --- |
| One person, code on this computer, wants an app | LeapMux Desktop in solo mode | Step 2, "LeapMux Desktop" |
| One person, code on this computer, wants a web browser or a background service | `leapmux up` | Step 2, "The `leapmux` command" |
| One person, code on a machine that this computer reaches over SSH (Linux, or macOS on Apple silicon) | One of the two rows above. Then add the machine over SSH. | Step 2, and then `https://leapmux.dev/docs/machines/ssh-hosts/` |
| A machine without an open SSH port, a Windows machine that this computer must control, or several people | A Hub on a server | `https://leapmux.dev/docs/guides/host-a-hub/` |

A person who uses LeapMux in solo mode can also add such a machine without a server. The machine must be able to open a network address of this computer. `https://leapmux.dev/docs/machines/outbound-worker/` has the steps.

`https://leapmux.dev/docs/getting-started/choose-a-setup/` compares the setups in detail.

## Step 2: Install LeapMux

Check these requirements first:

- **System:** macOS on Apple silicon, Windows on x64, or Linux on x64 or ARM64. No package exists for a Mac with an Intel processor.
- **A coding agent:** At least one supported agent is installed and signed in on the machine that runs it. `https://leapmux.dev/agents/` lists every agent. `https://leapmux.dev/docs/reference/agent-feature-matrix/index.md` holds a table of the commands that LeapMux looks for. On Windows, LeapMux does not find an agent that is installed only in WSL.
- **Git:** Worktrees need it.

Before you run a command that installs or changes something, tell the person what it does, and ask for their consent.

LeapMux is pre-release software. The Homebrew package names below have the suffix `@prerelease` until the first stable release. If a name does not work, read the current one on `https://leapmux.dev/download/`.

### LeapMux Desktop

- **macOS with Homebrew:**

  ```sh
  brew install --cask leapmux/tap/leapmux-desktop@prerelease
  ```

- **Every system without Homebrew:** `https://leapmux.dev/releases/default.txt` lists each file of the newest release. Each line holds a role, a SHA-256 checksum, a size, and a URL. Use the role `desktop-macos-arm64-dmg`, `desktop-windows-x64-msi`, `desktop-linux-amd64-deb`, or `desktop-linux-arm64-deb`. Download the file, and compare its checksum.
- **Debian or Ubuntu, after the download:** This command needs `sudo`:

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

Then ask the person to do this in the app, because you cannot do it for them:

1. Open **LeapMux Desktop** and click **Solo**.
2. On macOS, if the app asks, [grant Full Disk Access](https://leapmux.dev/docs/getting-started/operating-system-permissions/#full-disk-access) to **LeapMux Desktop**. Click **Launch**. LeapMux Desktop restarts once.

On Linux, prefer the `.deb` package. The `.AppImage` does not hold the `leapmux` command, so the agents in it cannot start other agents.

### The `leapmux` command

On macOS or Linux, install it into `~/.local/bin`:

```sh
curl -fsSL https://leapmux.dev/install.sh | sh
```

With Homebrew, run `brew install leapmux/tap/leapmux@prerelease` instead, and write `leapmux` in place of `~/.local/bin/leapmux` in the commands below. On Windows, use the role `cli-windows-amd64-zip` of the release list, and extract the archive.

LeapMux shows no prompt to a coding agent, so the first start needs both options `--startup` and `--yes`. Ask the person when LeapMux must run, and then run one of these commands:

```sh
# Start LeapMux when the person logs in. It stops when the person logs out.
~/.local/bin/leapmux up --startup=login --yes
```

```sh
# Start LeapMux when the computer starts. It also runs while nobody is logged in.
~/.local/bin/leapmux up --startup=boot --yes
```

- On a Linux server without a desktop session, only `--startup=boot` works. To open the page of the server, the person first runs `ssh -L 4327:127.0.0.1:4327 <user>@<server>` on their own computer.
- On macOS and Linux, `--startup=boot` needs `sudo`. If `sudo` asks for a password, ask the person to run the command in a terminal of their own.
- On Windows, choose [login startup](https://leapmux.dev/docs/getting-started/operating-system-permissions/#windows) for Computer Use. Only boot startup needs a Windows account password. Ask the person to run that command in their own terminal.

When the command prints `Solo started.`, ask the person to open `http://127.0.0.1:4327` and to set a password there. Do not choose the password for them.

### A container

Use a container for a server. Follow `https://leapmux.dev/docs/self-hosting/containers/`. The image is `ghcr.io/leapmux/leapmux:dev`, and the tag `:latest` exists after the first stable release. Two facts cause most problems:

- The image holds no coding agent. Add one, or the container has nothing to run.
- The first person who opens a new Hub becomes its administrator. Create the administrator before other people can reach the address.

## Step 3: Start the first two agents

The person can do this in the app with `https://leapmux.dev/docs/getting-started/quick-start/`. You can also do it with commands on the same computer. In solo mode, these commands need no sign-in. If your shell does not find `leapmux`, use its full path:

- After the install script: `~/.local/bin/leapmux`
- With LeapMux Desktop on macOS: `"/Applications/LeapMux Desktop.app/Contents/MacOS/leapmux"`. To add the command to other terminals, the person turns on the switch **Terminal** in **Preferences → Developer Tools**.
- With the `.AppImage` of LeapMux Desktop: The package does not hold the command. Install the `leapmux` command of Step 2 too, but do not run `leapmux up`, because LeapMux Desktop already runs LeapMux.

1. Check that LeapMux runs and which agents it found:

   ```sh
   leapmux doctor
   leapmux agent providers
   ```

2. Ask the person for a git repository and for two small tasks. Create a workspace, and open two agents in it. Replace `/path/to/repository` with the absolute path, `claude` with an agent of the list, and the names and messages with the tasks:

   ```sh
   WORKSPACE=$(leapmux workspace create "First session" -q)

   leapmux agent open --workspace "$WORKSPACE" --provider claude \
     --dir /path/to/repository --worktree explore \
     --message "Read this repository, and tell me in five sentences what it does. Do not change any file."

   leapmux agent open --workspace "$WORKSPACE" --provider claude \
     --dir /path/to/repository --worktree readme-fix \
     --message "Improve one unclear sentence in the README file. Do not change any other file, and do not commit."
   ```

Each command creates a new worktree and a new branch from the current branch, beside the repository: `<repository>-worktrees/explore`. A new worktree holds only the files of the last commit, so it has no `node_modules` and no `.env`.

Tell the person where to look: the workspace **First session** is in the left sidebar. The agents can ask for approval above the message box, and the person answers there.

## Step 4: Offer the Agent Skills

The skills teach a coding agent to use LeapMux, for example to split a task over several agents. Ask first, and then run:

```sh
leapmux setup agents --yes
```

This command adds files under `~/.agents/skills` and in the folders of the agents that it finds. `leapmux setup agents --off --yes` removes them.

## If something goes wrong

Find out which machine has the problem before you check paths or logs. These commands only read:

```sh
leapmux version
leapmux doctor
leapmux daemon solo status
leapmux worker list
leapmux agent providers
```

- **An agent is missing from the list:** LeapMux looks for its command in the login shell of the person. Check that a new terminal finds the command.
- **`leapmux up` fails with "the data directory is in use by another instance":** LeapMux Desktop runs in solo mode with the same data. Ask the person to quit one of the two.
- **Every other problem:** Read `https://leapmux.dev/docs/troubleshooting/`.

## Rules

- Never invent a command, an option, a setting, or a variable. Check it with `leapmux <command> --help`.
- Do not change a config file, sign in or out, or restart LeapMux without the consent of the person. A restart stops the agents and terminals that run.
- Remove tokens, keys, recovery codes, and private host names before you show a log to anybody.
- Give the person the next step, not a link to read.
- To look something up, fetch `https://leapmux.dev/llms-small.txt`, and read only the pages that you need. Each page also exists as Markdown: add `index.md` to its address.
