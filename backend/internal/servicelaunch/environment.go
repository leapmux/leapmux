package servicelaunch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// LoadEnvironment reads the YAML map shared by every native launch path.
// Explicit saved overrides take precedence over the file. Neither source
// may replace the selected account's identity or home directory.
func (s LaunchSpec) LoadEnvironment() (map[string]string, error) {
	return s.loadEnvironment(runtime.GOOS == "windows")
}

func (s LaunchSpec) loadEnvironment(caseInsensitive bool) (map[string]string, error) {
	sources, err := s.loadEnvironmentSources(caseInsensitive)
	if err != nil {
		return nil, err
	}
	return sources.Merge(), nil
}

// EnvironmentSources holds the two validated sources before the raw-key merge.
type EnvironmentSources struct {
	File  map[string]string
	Saved map[string]string
}

// Merge returns the environment in which a saved variable overrides the same
// variable in the file.
func (s EnvironmentSources) Merge() map[string]string {
	values := make(map[string]string, len(s.File)+len(s.Saved))
	maps.Copy(values, s.File)
	maps.Copy(values, s.Saved)
	return values
}

// OverlayEnvironment returns the inherited environment with the managed values
// applied using the platform's rules for matching variable names.
func OverlayEnvironment(inherited []string, overrides map[string]string) []string {
	return overlayEnvironment(inherited, overrides, runtime.GOOS == "windows")
}

func overlayEnvironment(inherited []string, overrides map[string]string, caseInsensitive bool) []string {
	remaining := maps.Clone(overrides)
	effective := make([]string, 0, len(inherited)+len(overrides))
	for _, entry := range inherited {
		name, _, _ := strings.Cut(entry, "=")
		key := environmentKey(name, caseInsensitive)
		if value, replaced := remaining[key]; replaced {
			effective = append(effective, key+"="+value)
			delete(remaining, key)
		} else {
			effective = append(effective, entry)
		}
	}
	// Preserve the order of inherited entries. Append new entries in a fixed
	// order so config keys with multiple raw spellings resolve consistently.
	for _, name := range slices.Sorted(maps.Keys(remaining)) {
		effective = append(effective, name+"="+remaining[name])
	}
	return effective
}

// LoadEnvironmentSources reads and validates both managed environment sources.
func (s LaunchSpec) LoadEnvironmentSources() (EnvironmentSources, error) {
	return s.loadEnvironmentSources(runtime.GOOS == "windows")
}

func (s LaunchSpec) loadEnvironmentSources(caseInsensitive bool) (EnvironmentSources, error) {
	values := make(map[string]string)
	if s.EnvironmentFile != nil {
		path := *s.EnvironmentFile
		if !filepath.IsAbs(path) {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file must have an absolute path")
		}
		file, err := openEnvironmentFile(path)
		if err != nil {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: open the environment file %q: %w", path, err)
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: inspect the environment file %q: %w", path, err)
		}
		const maxEnvironmentBytes = 16 << 20
		if !info.Mode().IsRegular() || info.Size() > maxEnvironmentBytes {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q must be a regular file of at most %d bytes", path, maxEnvironmentBytes)
		}
		data, err := io.ReadAll(io.LimitReader(file, maxEnvironmentBytes+1))
		if err != nil {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: read the environment file %q: %w", path, err)
		}
		if len(data) > maxEnvironmentBytes {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q exceeds %d bytes", path, maxEnvironmentBytes)
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		var document yaml.Node
		if err := decoder.Decode(&document); err != nil {
			// Parser errors can contain secret values from the input.
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q must contain one YAML map of strings", path)
		}
		if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q must contain a YAML map of strings", path)
		}
		mapping := document.Content[0]
		for i := 0; i < len(mapping.Content); i += 2 {
			key, value := mapping.Content[i], mapping.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
				return EnvironmentSources{}, fmt.Errorf("servicelaunch: each environment entry in %q must have a string key and a string value", path)
			}
			name := environmentKey(key.Value, caseInsensitive)
			if _, exists := values[name]; exists {
				return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q contains a duplicate key", path)
			}
			if err := validateEnvironmentEntry(key.Value, value.Value); err != nil {
				return EnvironmentSources{}, fmt.Errorf("servicelaunch: environment file %q: %w", path, err)
			}
			values[name] = value.Value
		}
		var extra yaml.Node
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return EnvironmentSources{}, fmt.Errorf("servicelaunch: the environment file %q must contain exactly one YAML document", path)
		}
	}
	overrides, err := normalizedRuntimeEnvironment(s.RuntimeEnvironment, caseInsensitive)
	if err != nil {
		return EnvironmentSources{}, err
	}
	return EnvironmentSources{File: values, Saved: overrides}, nil
}

func validateEnvironmentEntry(key, value string) error {
	if key == "" {
		return fmt.Errorf("the environment contains an empty key")
	}
	for i, character := range key {
		if character != '_' && (character < 'A' || character > 'Z') && (character < 'a' || character > 'z') && (i == 0 || character < '0' || character > '9') {
			return fmt.Errorf("the environment contains an invalid key")
		}
	}
	if protectedIdentityVariables[strings.ToUpper(key)] {
		return fmt.Errorf("%s states the service account's identity and cannot come from the runtime environment", key)
	}
	if strings.ContainsRune(value, 0) {
		return fmt.Errorf("the environment value for %s contains a null character", key)
	}
	return nil
}

func environmentKey(key string, caseInsensitive bool) string {
	if caseInsensitive {
		return strings.ToUpper(key)
	}
	return key
}

func normalizedRuntimeEnvironment(overrides map[string]string, caseInsensitive bool) (map[string]string, error) {
	values := make(map[string]string, len(overrides))
	for key, value := range overrides {
		name := environmentKey(key, caseInsensitive)
		if _, duplicate := values[name]; duplicate {
			return nil, fmt.Errorf("the runtime environment contains duplicate variable names")
		}
		if err := validateEnvironmentEntry(key, value); err != nil {
			return nil, err
		}
		values[name] = value
	}
	return values, nil
}
