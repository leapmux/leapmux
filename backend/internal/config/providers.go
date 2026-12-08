package config

import (
	"os"
	"strings"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

func confmapProvider(m map[string]interface{}) koanf.Provider {
	return confmap.Provider(m, Delim)
}

func fileProvider(path string) koanf.Provider {
	return file.Provider(path)
}

func yamlParser() koanf.Parser {
	return yaml.Parser()
}

// EnvKey maps a raw environment variable name to a config key.
func EnvKey(name, prefix string) string {
	suffix, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return ""
	}
	return strings.ToLower(suffix)
}

// EnvironmentInput holds the effective environment for config loading.
// A nil input reads the process environment.
type EnvironmentInput []string

// EnvironmentLayers holds environment sources in increasing precedence.
// Nil reads the process environment as one layer. A non-nil empty value reads
// no environment. Each layer normalizes its keys before the next layer merges.
type EnvironmentLayers []EnvironmentInput

// Getenv returns the value of the environment variable name as the layers give
// it: the last layer that sets the variable wins, and a nil layer, like nil
// layers, reads the process environment. A variable that no layer sets is "".
func (l EnvironmentLayers) Getenv(name string) string {
	if l == nil {
		return os.Getenv(name)
	}
	value := ""
	for _, input := range l {
		if input == nil {
			if v, ok := os.LookupEnv(name); ok {
				value = v
			}
			continue
		}
		for _, entry := range input {
			if key, v, ok := strings.Cut(entry, "="); ok && key == name {
				value = v
			}
		}
	}
	return value
}

// envProvider reads the environment as koanf keys. Keys in listKeys take a
// comma-delimited value and become a []string, which is the one shape a
// list-typed field can unmarshal from: koanf's env provider stores whatever
// the callback returns, so a repeated option is the callback returning a slice
// (see env.Opt.TransformFunc). Every other key stays a string.
//
// A list key's VALUE that must contain a comma belongs in the config file or a
// repeated flag, where it needs no separator at all.
func envProvider(prefix string, listKeys map[string]bool, input EnvironmentInput) koanf.Provider {
	var environ func() []string
	if input != nil {
		environ = func() []string { return input }
	}
	return env.Provider(Delim, env.Opt{
		Prefix:      prefix,
		EnvironFunc: environ,
		TransformFunc: func(s string, value string) (string, any) {
			key := EnvKey(s, prefix)
			if listKeys[key] {
				return key, SplitListValue(value)
			}
			return key, value
		},
	})
}
