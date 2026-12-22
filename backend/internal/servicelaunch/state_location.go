package servicelaunch

import (
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// SpecificationPath returns the path where the service of s looks for its own
// specification. inherited is the environment that the native manager gives the
// service. The managed environment of s overrides it, and the account database
// gives the home directory, because the service applies both when it starts.
func (s LaunchSpec) SpecificationPath(inherited func(string) string) (string, error) {
	managed, err := s.LoadEnvironment()
	if err != nil {
		return "", err
	}
	account, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("servicelaunch: read the account of the service: %w", err)
	}
	return lifecycle.ServiceSpecPathIn(func(name string) string {
		if value, exists := managed[name]; exists {
			return value
		}
		return inherited(name)
	}, account.HomeDir, s.DataDirectory), nil
}

// ShareStateLocation makes the service of spec use the state directory of this
// command. This command writes the specification there, and it also reads the
// logs of the service from there.
//
// A native manager passes on no variable of the shell. Without this step, a
// service of a user who exports XDG_STATE_HOME looks for its specification in
// the default directory, and it refuses to start.
//
// spec stays as it is when the service already uses the directory. A repeated
// command then finds an unchanged configuration.
func ShareStateLocation(spec *lifecycle.ServiceSpec) error {
	variables := accountpaths.StateDirVariables()
	// The native manager can know such a variable on its own. This command
	// cannot see that, so it passes on its own value in every case.
	inherited := func(name string) string {
		if slices.Contains(variables, name) {
			return ""
		}
		return os.Getenv(name)
	}
	want := lifecycle.PathsOf(spec.DataDirectory).ServiceSpec
	path, err := LaunchSpec(*spec).SpecificationPath(inherited)
	if err != nil || path == want {
		return err
	}
	values := maps.Clone(spec.RuntimeEnvironment)
	if values == nil {
		values = make(map[string]string)
	}
	for _, name := range variables {
		if value := os.Getenv(name); filepath.IsAbs(value) {
			values[name] = value
		} else {
			delete(values, name)
		}
	}
	shared := *spec
	shared.RuntimeEnvironment = values
	path, err = LaunchSpec(shared).SpecificationPath(inherited)
	if err != nil {
		return err
	}
	if path != want {
		if spec.EnvironmentFile != nil {
			return fmt.Errorf("the environment file %s moves the state directory of the service to %s, but this command uses %s: set %s in your shell to the values of the file, or remove them from the file",
				*spec.EnvironmentFile, filepath.Dir(path), filepath.Dir(want), strings.Join(variables, " and "))
		}
		return fmt.Errorf("the service would use the state directory %s, but this command uses %s: run the command with the home directory of the account", filepath.Dir(path), filepath.Dir(want))
	}
	spec.RuntimeEnvironment = values
	return nil
}
