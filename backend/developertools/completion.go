package developertools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/version"
)

var shellNames = map[leapmuxv1.SetupShell]string{
	leapmuxv1.SetupShell_SETUP_SHELL_BASH:       "bash",
	leapmuxv1.SetupShell_SETUP_SHELL_ZSH:        "zsh",
	leapmuxv1.SetupShell_SETUP_SHELL_FISH:       "fish",
	leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL:    "nushell",
	leapmuxv1.SetupShell_SETUP_SHELL_ELVISH:     "elvish",
	leapmuxv1.SetupShell_SETUP_SHELL_POWERSHELL: "powershell",
}

func shellFamily(name string) leapmuxv1.SetupShell {
	switch name {
	case "nu":
		return leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL
	case "pwsh", "pwsh-preview", "powershell-preview":
		return leapmuxv1.SetupShell_SETUP_SHELL_POWERSHELL
	}
	for family, spelling := range shellNames {
		if name == spelling {
			return family
		}
	}
	return leapmuxv1.SetupShell_SETUP_SHELL_UNSPECIFIED
}

const maxCompletionScript = 1 << 20

var errSetupOutputLimit = errors.New("the verification or completion output exceeds its size limit")

type scriptOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (out *scriptOutput) Write(data []byte) (int, error) {
	if len(data) > max(maxCompletionScript, out.limit)-out.buffer.Len() {
		return 0, errSetupOutputLimit
	}
	return out.buffer.Write(data)
}

// runGenerator executes only the CLI supplied by the launcher. Looking up a
// command on PATH here would execute the file whose ownership setup must inspect.
func runGenerator(ctx context.Context, program string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(program) {
		return nil, errors.New("this installation has no trusted completion generator")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	before, err := executableEvidence(ctx, &inventory{}, program)
	if err != nil {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	file, err := openVerificationExecutable(before)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	cmd := exec.CommandContext(ctx, program, args...)
	bindVerificationExecutable(cmd, file, before.resolved)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{}
	for _, key := range []string{"SystemRoot", "TZ"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	// JSON can escape a single script byte as six bytes.
	output := scriptOutput{limit: 6*maxCompletionScript + 4096}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("run the bundled CLI: %w", err)
	}
	after, err := executableEvidence(ctx, &inventory{}, program)
	if err != nil || after.revision != before.revision {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	return output.buffer.Bytes(), nil
}

func completionScript(ctx context.Context, generator string, family leapmuxv1.SetupShell) ([]byte, error) {
	name, ok := shellNames[family]
	if !ok {
		return nil, errors.New("unsupported completion shell")
	}
	data, err := runGenerator(ctx, generator, "completion", name, "--json")
	if err != nil {
		return nil, err
	}
	var response struct {
		Data struct {
			Script        string `json:"script"`
			BuildIdentity string `json:"build_identity"`
		}
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, errors.New("the CLI returned an invalid completion response")
	}
	if response.Data.BuildIdentity != version.Format() {
		return nil, errors.New("the completion generator and this installation have different build identities")
	}
	script := []byte(response.Data.Script)
	if len(bytes.TrimSpace(script)) == 0 || len(script) > maxCompletionScript {
		return nil, errors.New("the CLI returned an empty or oversized completion script")
	}
	return script, nil
}

// completionFileNames lists the files that the interactive shell discovers.
// Bash and fish look up the initial command before executing any registration
// in the primary file.
func completionFileNames(shell leapmuxv1.SetupShell) []string {
	switch shell {
	case leapmuxv1.SetupShell_SETUP_SHELL_BASH:
		return []string{"leapmux", "lmx"}
	case leapmuxv1.SetupShell_SETUP_SHELL_ZSH:
		return []string{"_leapmux"}
	case leapmuxv1.SetupShell_SETUP_SHELL_FISH:
		return []string{"leapmux.fish", "lmx.fish"}
	case leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL:
		return []string{"leapmux-completion.nu"}
	case leapmuxv1.SetupShell_SETUP_SHELL_ELVISH:
		return []string{"leapmux-completion.elv"}
	case leapmuxv1.SetupShell_SETUP_SHELL_POWERSHELL:
		return []string{"leapmux-completion.ps1"}
	default:
		return nil
	}
}

func completionFileContent(name string, script []byte) []byte {
	if name == "lmx.fish" {
		return []byte("complete -c lmx -w leapmux\n")
	}
	return script
}
