# Run a remote command or transfer files

Use this reference to run one program on another Worker, or to copy files to it or from it. For work on your own machine, use your own shell. For a program that needs a screen or stays open, use a terminal tab.

When the files are already on the other Worker, run the program there. Do not copy them first.

## Get authorization

- **Not needed:** a command that only reads, and a build or a test in a checkout that exists on the Worker.
- **Needed:** a command that cannot be undone, or that changes something outside its checkout, such as a deletion, a push, a restart of a service, or an installation of software. Also each transfer of files, because it shows them to another machine.

An authorization covers only the commands and the Workers that the user named. It never covers a Worker that you chose yourself.

## Run a program

```sh
leapmux worker exec name:build --dir /srv/app --timeout 10m -- npm test
leapmux worker exec name:build --dir '~/app' --env CI=true --shell -- 'pwd && git status'
leapmux worker exec name:build --stdin -- gzip -c < input.bin > output.gz
```

- Write the flags of LeapMux before `--`, and the program with its arguments after it. Omit the Worker target to use the default Worker. The Worker starts the program directly. Pass `--shell` (or `--shell=<shell>`) with one command string after `--` when you need shell syntax.
- `--dir` takes an absolute path on the Worker, or a quoted path that starts with `~/` so the Worker expands it. The default is the home directory of its user.
- Your own shell handles `<` and `>`, on your machine. `--stdin` sends your input to the program. Without it, the program gets no input.
- `--timeout` stops the program, at most after 24 hours. Without it, the program has no limit.
- Do not start a background service with this command. On Unix, the Worker stops the program and the child processes that it observed. A process that detached itself can continue.
- Never write a secret in an argument or in a log that others read.

**Exit code:** the command exits with the exit code of the program. LeapMux also uses exit codes, such as `7` for a lost connection. To tell them apart, give a new local file:

```sh
leapmux worker exec name:build --dir /srv/app --status-file "$LEAPMUX_DIR/tmp/build-status.json" -- npm test
```

The file holds the result of the program, or the failure of LeapMux. When the file is missing, the outcome is unknown. In place of `--status-file`, `--json` prints records with base64 output, and the last record holds `exit_code`. The command itself then exits `1` for every failure of the program.

**When the connection breaks:** the Worker stops the program immediately, and the outcome is unknown. Look at the Worker before you run the command again.

## Copy files

```sh
leapmux file put --worker name:build ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build /srv/test/result.bin ./result.bin
leapmux file put --worker name:build -r --dry-run ./fixtures /srv/test/fixtures
leapmux file get --worker name:build -r /srv/test/logs ./logs
```

The first path is the source, and the second one is the exact destination. The remote path is an absolute path. `-` as the local path is a pipe.

- **A destination that exists:** the command refuses it with exit code `5`. `--overwrite` replaces a file. Pass it only when the user agreed. When another program replaces the file after the final check, the new file is lost.
- **A directory:** pass `-r`, and a destination that does not exist. The command never merges two directories.
- **A missing parent directory:** pass `--mkdir`.
- **Links and special files:** the command refuses them.
- **Limits:** at most 2 GiB and 100,000 entries for each transfer. Both machines need free space for a temporary copy.
- **Progress:** a transfer that takes longer than a few seconds prints progress on stderr (a live line in a terminal, or one line every 10 seconds otherwise). Pass `-q` to suppress it.
- **A dry run** can read the whole source, and also a pipe, to measure it.

Prefer a destination path to `> file`, because your shell empties the file before the command starts. When the command ends without a result, look at the destination before you copy again.
