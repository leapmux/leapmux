---
title: "Run Commands on Another Machine"
description: "Run a program on another machine and get its output and exit code, copy files to and from it, and use a machine that you reach over SSH only."
type: docs
weight: 4
---

You can run a program on each of your machines from one shell. The commands on this page need no open port and no login on the other machine, because they use the same encrypted connection as the app. A machine that runs agents for you is called a Worker.

The examples use a Worker with the name `build-box`. `leapmux worker list` prints the names of your Workers.

## Run a program

{{< tip-of-the-day >}}
Run a build on another machine with `leapmux worker exec name:<machine> --dir <folder> -- <command>`. You get its output and its exit code.
{{< /tip-of-the-day >}}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

You see the output while the program runs. When the program ends, `leapmux worker exec` exits with the same exit code, so a script fails when the tests fail.

- Put all flags of `leapmux` before `--`. Everything after it is the program with its arguments. You can omit the Worker name to use the default Worker.
- `--dir` takes a full path on the Worker, or a path that starts with `~/` in quotes so the Worker expands it (`--dir '~/app'`). Without it, the program starts in your home folder there.
- `--timeout 20m` stops the program after 20 minutes, and the command exits with 6. Without it, no limit applies. The largest value is 24 hours.
- `--env NAME=value` sets a variable, and `--stdin` sends your standard input to the program.

LeapMux starts the program directly, without a shell. To use `&&`, a pipe, or `*`, pass `--shell` (or `--shell=<shell>`) with one command string after `--`. When the Worker does not find a program such as `npm`, start a login shell such as `bash -lc` directly so it reads the profile of your account:

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

Your own shell handles `<` and `>` outside the quotation marks. This command sends the local file `data` to the Worker, and writes the result to `data.gz` on your computer:

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

The program has no terminal, so it cannot ask you a question. For a program that needs a terminal, open a shell with `leapmux worker shell name:build-box`, or a [terminal tab](/docs/workspace/terminals/).

### Tell a failed program from a failed connection

A program can end with the same number that `leapmux` uses for its own errors. For example, 7 also means that the Worker is not available. When a script must know the difference, save a report:

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

The file must not exist before. After the run, it holds `data` with the exit code of the program, or `error` with the reason why LeapMux could not run it.

With `--json`, the command prints records. The output of the program is in base64, and `.data.exit_code` of the last record holds the exit code. The command itself then exits with 1 for every program that failed.

## Copy files

{{< tip-of-the-day >}}
Copy a file to another machine with `leapmux file put --worker name:<machine> <file> <path>`, and get one back with `leapmux file get`.
{{< /tip-of-the-day >}}

The source comes first, and then the exact destination. The path on the Worker must be a full path:

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| Flag | What it does |
| --- | --- |
| `-r` | Copies a folder. The destination must not exist. |
| `--mkdir` | Creates the missing folders above the destination |
| `--overwrite` | Replaces one file that exists. Without it, the command exits with 5. |
| `--dry-run` | Checks both paths and copies nothing. It reads the complete source to find its size. |

- One copy can hold 2 GiB and 100,000 files and folders at most. Both machines need free space for a temporary copy.
- LeapMux does not copy symbolic links. A folder that holds one makes the command fail.
- Use `-` in place of the local path to read from standard input or to write to standard output.
- A copy that takes longer than a few seconds prints its progress on standard error. Pass `-q` to suppress it.

To copy source code, `git push` and `git fetch` are often simpler.

## Use a machine over SSH

If you can reach a machine with `ssh`, you can use it in the same commands, even when LeapMux never ran on it. Replace `gpu-box` with a host of your SSH config or with `user@host`:

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

At the first use, LeapMux copies its program to the machine. [Add a Machine over SSH](/docs/machines/ssh-hosts/) explains which systems work.

- A command that takes `--worker` also takes `--worker ssh:gpu-box`.
- To use the machine in each command, set `LEAPMUX_SSH=gpu-box`, or run `leapmux context use --ssh gpu-box`. A `--worker` in the command wins.
- In a script, SSH cannot ask you about an unknown host key. Check the key, and save it once: `leapmux ssh trust gpu-box`. With `--yes`, the command does not ask.
- If your Hub needs a sign-in, LeapMux can ask you to [prove your identity](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) at the first connection of a machine. A script cannot give this proof, so connect the machine once before the script runs.

### Where the SSH connection starts

| Your situation | What runs `ssh` |
| --- | --- |
| One of your Workers can run `ssh`, for example your own computer in solo mode | That Worker. If you have several, select one with `--via-worker`. |
| You use a Hub, but no such Worker is online | The computer where you type the command, until the command ends |
| You use no Hub at all | The computer where you type the command, until the command ends |
| You are in a tab in LeapMux | The command starts no connection. It can use only the machines that are connected already. |

When the computer where you type runs `ssh`, each command connects again. To keep the machine connected, run `leapmux ssh bridge gpu-box` in another terminal window. If the machine can reach the Hub itself, `leapmux ssh connect gpu-box` connects it without an open window.

### Without a Hub

When you never signed in to a Hub and LeapMux does not run on your computer, `--ssh` still works. The command starts a temporary, private LeapMux for this one run. At the end, it deletes everything that it put on the other machine, except its program.

These commands work in this case:

- `worker exec`, `worker shell`, `worker ping`, and `worker info`
- `file list`, `read`, `search`, `put`, and `get`
- `git` and `worktree`, except for snapshots and their checks
- `tunnel`, `usage`, `terminal shells`, and `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers`, and `agent sessions`

Other commands, such as `tree`, `workspace`, `tab`, or `agent open` without `--wait`, need a LeapMux that continues to run. Start it with `leapmux up` first.

## If something goes wrong

- **The connection ends during `worker exec`:** The Worker stops the program right away, and you do not know if the program finished. Look at the machine before you run a command again that changes something.
- **A program continues to run after the command ended or after `Ctrl+C`:** LeapMux stops the program and the programs that it started. On macOS and Linux, a program that detaches itself, such as a background service, can stay. Do not start services in this way.
- **A copy ends without a result:** Look at the destination before you repeat the command.
- **`--ssh` fails because your Hub does not answer:** After a sign-in, the command always uses that Hub. To work [without a Hub](#without-a-hub) for one command, set `LEAPMUX_CONTROL_CONFIG_DIR` to a new, empty folder.
- **SSH does not know the key of the machine, or the key changed:** See [Add a Machine over SSH](/docs/machines/ssh-hosts/).

## Related

- [Verify Parallel Work Before You Merge](/docs/guides/verify-parallel-work/): run your tests on a combined change on another machine.
- [Reach a Service on Another Machine](/docs/machines/tunnels/): use a port of a remote machine.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) and [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): all flags.
