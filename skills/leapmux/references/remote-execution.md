# Run a remote command or transfer files

Use the ordinary shell for local commands. Use a terminal when a process needs a PTY or a persistent interactive session. When files already exist on the Worker, run a trusted non-interactive program directly.

```sh
leapmux worker exec name:build --dir /srv/app --timeout 10m -- task lint-backend
leapmux worker exec name:build --env CI=true -- sh -c 'pwd && git status'
leapmux worker exec name:build --stdin --status-file "$RECEIPT" -- gzip -c < input.bin > output.gz
```

The default directory is the Worker user's home. Put all LeapMux flags before the delimiter. Everything after it is a literal argument after local shell expansion. Redirection is local. Stdin is closed by default. With `--stdin`, EOF closes the input pipe while stdout and stderr drain separately. Interrupt requests process termination.

Raw mode passes through the child exit code. A child and a transport failure can both return 7. Choose a fresh local receipt path to distinguish a child result from a LeapMux error. An absent receipt or lost connection can mean an unknown outcome. Inspect before retrying. Alternatively use `--json` for a stream of typed records with base64 byte chunks. Never put secrets in command arguments or shared logs.

```sh
leapmux file put --worker name:build ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build /srv/test/result.bin ./result.bin
leapmux file put --worker name:build -r --dry-run ./fixtures /srv/test/fixtures
leapmux file get --worker name:build -r /srv/test/logs ./logs
```

Local means the machine running the CLI. The first operand is the source and the second is the exact destination. Use absolute remote paths. Pass `-` for one local stream. Local shell redirection can truncate a file before the command starts. Prefer a destination operand for overwrite protection. Use `--mkdir` for missing parents and `--recursive` for a new directory. A transfer rejects links and special files. Never merge directories or use `--overwrite` without authorization. Confirm the source, destination and data disclosure before transfer. Inspect a destination after losing the final receipt.
