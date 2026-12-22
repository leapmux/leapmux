package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	internalconfig "github.com/leapmux/leapmux/internal/config"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
)

var errManagedRunSelected = errors.New("managed run selected after flag parsing")

type managedRunSelection struct {
	specPath      string
	dataDirectory *string
}

// managedRun validates parsed selectors against the private saved specification
// before runtime publication. The specification supplies all effective settings.
func managedRun(mode string, selection managedRunSelection) (*lifecycle.ServiceSpec, []string, error) {
	path := selection.specPath
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("managed launch requires an absolute service specification path")
	}
	spec, err := lifecycle.ReadServiceSpec(path)
	if err != nil {
		return nil, nil, fmt.Errorf("managed launch cannot read its service specification: %w", err)
	}
	launch, err := servicelaunch.LaunchSpecFromService(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("managed launch has an invalid specification: %w", err)
	}
	canonical, err := lifecycle.CanonicalDir(spec.DataDirectory)
	if err != nil {
		return nil, nil, fmt.Errorf("managed launch cannot resolve its data directory: %w", err)
	}
	if spec.Mode.String() != mode || spec.AccountID != lifecycle.CurrentAccountID() || spec.AccountName != currentAccountName() ||
		canonical != spec.DataDirectory ||
		spec.InstanceID != lifecycle.NewInstanceID(spec.AccountID, spec.Mode, canonical).String() {
		return nil, nil, fmt.Errorf("managed launch specification does not match the selected account, mode, or data directory")
	}
	// The managed environment does not apply yet, and it can move the state
	// directory, so lifecycle.PathsOf would give another path here.
	expectedPath, err := launch.SpecificationPath(os.Getenv)
	if err != nil {
		return nil, nil, fmt.Errorf("managed launch cannot locate its state directory: %w", err)
	}
	if filepath.Clean(path) != expectedPath {
		return nil, nil, fmt.Errorf("managed launch specification %s is not the one of its data directory, %s", path, expectedPath)
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, fmt.Errorf("managed launch cannot identify its executable: %w", err)
	}
	actual, actualErr := os.Stat(executable)
	expected, expectedErr := os.Stat(spec.Executable)
	if actualErr != nil || expectedErr != nil || !os.SameFile(actual, expected) {
		return nil, nil, fmt.Errorf("managed launch executable differs from the saved specification")
	}
	if selection.dataDirectory != nil && *selection.dataDirectory != spec.DataDirectory {
		return nil, nil, fmt.Errorf("managed launch data directory differs from the saved specification")
	}
	return &spec, managedConfigArguments(spec), nil
}

func managedConfigArguments(spec lifecycle.ServiceSpec) []string {
	return append([]string{"--config", spec.ConfigFile, "--data-dir", spec.DataDirectory}, spec.RuntimeArguments...)
}

// managedEnvironment prepares the exported variables and the configuration
// environment from one read of the launch's sources.
func managedEnvironment(launch servicelaunch.LaunchSpec) (map[string]string, internalconfig.EnvironmentLayers, error) {
	sources, err := launch.LoadEnvironmentSources()
	if err != nil {
		return nil, nil, err
	}
	values := sources.Merge()
	layers, err := managedConfigurationLayers(launch.Mode, sources, os.Environ())
	return values, layers, err
}

// managedConfigurationLayers keeps source precedence until after each layer's
// names normalize. Process exports still use the platform-specific raw merge.
func managedConfigurationLayers(role lifecycle.Role, sources servicelaunch.EnvironmentSources, inherited []string) (internalconfig.EnvironmentLayers, error) {
	modeInput, err := managedEncryptionModeInput(role, sources)
	if err != nil {
		return nil, err
	}
	prefix := managedEncryptionModePrefix(role)
	filterMode := func(input internalconfig.EnvironmentInput) internalconfig.EnvironmentInput {
		filtered := make(internalconfig.EnvironmentInput, 0, len(input))
		for _, entry := range input {
			name, _, _ := strings.Cut(entry, "=")
			normalized := internalconfig.EnvKey(name, prefix)
			if normalized != "encryption_mode" && !strings.HasPrefix(normalized, "encryption_mode"+internalconfig.Delim) {
				filtered = append(filtered, entry)
			}
		}
		return filtered
	}
	entries := func(values map[string]string) internalconfig.EnvironmentInput {
		input := make(internalconfig.EnvironmentInput, 0, len(values))
		for _, name := range slices.Sorted(maps.Keys(values)) {
			input = append(input, name+"="+values[name])
		}
		return input
	}
	layers := internalconfig.EnvironmentLayers{
		filterMode(internalconfig.EnvironmentInput(inherited)),
		filterMode(entries(sources.File)),
		filterMode(entries(sources.Saved)),
	}
	layers[len(layers)-1] = append(layers[len(layers)-1], modeInput...)
	return layers, nil
}

func managedEncryptionModePrefix(role lifecycle.Role) string {
	switch role {
	case lifecycle.RoleWorker:
		return workerconfig.EnvironmentPrefix
	case lifecycle.RoleSolo, lifecycle.RoleDev:
		return hubconfig.EnvironmentPrefix
	default:
		return ""
	}
}

// managedEncryptionModeInput supplies the one canonical mode entry to both
// preflight and the managed child. Other settings retain their source layers.
func managedEncryptionModeInput(role lifecycle.Role, sources servicelaunch.EnvironmentSources) (internalconfig.EnvironmentInput, error) {
	prefix := managedEncryptionModePrefix(role)
	if prefix == "" {
		return internalconfig.EnvironmentInput{}, nil
	}

	const key = "encryption_mode"
	lookup := func(values map[string]string) (*string, error) {
		var resolved *string
		for name, value := range values {
			if internalconfig.EnvKey(name, prefix) != key {
				continue
			}
			if resolved != nil && *resolved != value {
				return nil, errors.New("conflicting environment variables for the encryption mode")
			}
			resolved = new(value)
		}
		return resolved, nil
	}
	file, err := lookup(sources.File)
	if err != nil {
		return nil, fmt.Errorf("environment file: %w", err)
	}
	saved, err := lookup(sources.Saved)
	if err != nil {
		return nil, fmt.Errorf("saved environment: %w", err)
	}
	mode := saved
	if mode == nil {
		mode = file
	}

	if mode != nil {
		return internalconfig.EnvironmentInput{prefix + strings.ToUpper(key) + "=" + *mode}, nil
	}
	return internalconfig.EnvironmentInput{}, nil
}

func applyManagedEnvironment(spec lifecycle.ServiceSpec, values map[string]string) (func() error, error) {
	account, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("managed launch cannot read its account: %w", err)
	}
	// The account database supplies identity values, independent of the
	// invoking shell and any administrator who authorized installation.
	for key, value := range map[string]string{
		"HOME": account.HomeDir, "USER": account.Username, "LOGNAME": account.Username,
		"USERNAME": account.Username, "UID": account.Uid, "EUID": account.Uid,
		"USERPROFILE": account.HomeDir, "HOMEDRIVE": filepath.VolumeName(account.HomeDir),
		"HOMEPATH": strings.TrimPrefix(account.HomeDir, filepath.VolumeName(account.HomeDir)),
	} {
		values[key] = value
	}
	prior := make(map[string]*string, len(values))
	directory, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	restore := func() error {
		var result error
		for key, value := range prior {
			if value == nil {
				result = errors.Join(result, os.Unsetenv(key))
			} else {
				result = errors.Join(result, os.Setenv(key, *value))
			}
		}
		return errors.Join(result, os.Chdir(directory))
	}
	for key, value := range values {
		if original, exists := os.LookupEnv(key); exists {
			prior[key] = new(original)
		} else {
			prior[key] = nil
		}
		if err := os.Setenv(key, value); err != nil {
			return nil, errors.Join(err, restore())
		}
	}
	if err := os.Chdir(spec.WorkingDirectory); err != nil {
		return nil, errors.Join(err, restore())
	}
	return restore, nil
}
