//go:build darwin || linux

package servicelaunch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/atomicfile"
)

type privilegedDefinitionCommand func(context.Context, []string) error

func runPrivilegedDefinitionCommand(ctx context.Context, args []string) error {
	command := exec.CommandContext(ctx, "/usr/bin/sudo", args...)
	command.Stdin = os.Stdin
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		return fmt.Errorf("authorize the native definition change: %w: %s", err, output.String())
	}
	return nil
}

type definitionCommands struct {
	stage                   string
	install, rename, remove []string
}

func commandsForDefinition(spec LaunchSpec, path string) (definitionCommands, error) {
	if err := validateSystemDefinitionPath(spec, path); err != nil {
		return definitionCommands{}, err
	}
	stage := filepath.Join(lifecycle.PathsOf(spec.DataDirectory).RuntimeDir, "native-definition")
	return definitionCommands{
		stage:   stage,
		install: []string{"/usr/bin/install", "-m", "0644", "-o", "0", "-g", "0", stage, path + ".new"},
		rename:  []string{"/bin/mv", "-f", "--", path + ".new", path},
		remove:  []string{"/bin/rm", "-f", "--", path},
	}, nil
}

func publishNativeDefinition(ctx context.Context, spec LaunchSpec, path string, data []byte) error {
	return publishNativeDefinitionWith(ctx, spec, path, data, runPrivilegedDefinitionCommand)
}

func publishNativeDefinitionWith(ctx context.Context, spec LaunchSpec, path string, data []byte, run privilegedDefinitionCommand) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if spec.Startup == lifecycle.StartupLogin {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return atomicfile.WriteFileDurable(path, data, 0o644)
	}
	commands, err := commandsForDefinition(spec, path)
	if err != nil {
		return err
	}
	// Stage under the instance's private runtime directory. Administrator
	// authorization applies only to publication of this native definition.
	runtimeDir := lifecycle.PathsOf(spec.DataDirectory).RuntimeDir
	if err := atomicfile.MkdirAllPrivate(runtimeDir); err != nil {
		return err
	}
	stage := commands.stage
	if err := atomicfile.WriteFileDurable(stage, data, 0o600); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.Remove(stage)) }()
	if err := run(ctx, commands.install); err != nil {
		return err
	}
	// The complete root-owned file replaces the definition in one rename.
	// An interrupted publication leaves only this instance's .new file,
	// which the next repair replaces before trying the rename again.
	return run(ctx, commands.rename)
}

func removeNativeDefinition(ctx context.Context, spec LaunchSpec, path string) error {
	return removeNativeDefinitionWith(ctx, spec, path, runPrivilegedDefinitionCommand)
}

func removeNativeDefinitionWith(ctx context.Context, spec LaunchSpec, path string, run privilegedDefinitionCommand) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if spec.Startup == lifecycle.StartupLogin {
		return os.Remove(path)
	}
	commands, err := commandsForDefinition(spec, path)
	if err != nil {
		return err
	}
	return run(ctx, commands.remove)
}

func validateSystemDefinitionPath(spec LaunchSpec, path string) error {
	// Removal must remain possible when the provider environment file is
	// missing. Its contents do not participate in native definition identity.
	if err := ValidateLaunchSpec(spec); err != nil {
		return err
	}
	if spec.Startup != lifecycle.StartupBoot {
		return fmt.Errorf("system definition changes require boot startup")
	}
	mac := filepath.Join("/Library/LaunchDaemons", "com.leapmux."+spec.Mode.String()+"."+spec.InstanceID+".plist")
	linux := filepath.Join("/etc/systemd/system", "leapmux-"+spec.Mode.String()+"-"+spec.InstanceID+".service")
	if path != mac && path != linux {
		return fmt.Errorf("the system definition path does not match this instance")
	}
	return nil
}
