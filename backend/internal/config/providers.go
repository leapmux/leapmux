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

// EnvironmentInput supplies one managed config key. A nil Value excludes all
// inherited spellings of that key and lets the YAML or default provide it.
type EnvironmentInput struct {
	Key   string
	Value *string
}

func (i *EnvironmentInput) environ(prefix string) func() []string {
	if i == nil {
		return nil
	}
	return func() []string {
		source := os.Environ()
		selected := source[:0]
		for _, entry := range source {
			name, _, _ := strings.Cut(entry, "=")
			if EnvKey(name, prefix) != i.Key {
				selected = append(selected, entry)
			}
		}
		if i.Value != nil {
			selected = append(selected, prefix+strings.ToUpper(i.Key)+"="+*i.Value)
		}
		return selected
	}
}

// envProvider reads the environment as koanf keys. Keys in listKeys take a
// comma-delimited value and become a []string, which is the one shape a
// list-typed field can unmarshal from: koanf's env provider stores whatever
// the callback returns, so a repeated option is the callback returning a slice
// (see env.Opt.TransformFunc). Every other key stays a string.
//
// A list key's VALUE that must contain a comma belongs in the config file or a
// repeated flag, where it needs no separator at all.
func envProvider(prefix string, listKeys map[string]bool, input *EnvironmentInput) koanf.Provider {
	return env.Provider(Delim, env.Opt{
		Prefix:      prefix,
		EnvironFunc: input.environ(prefix),
		TransformFunc: func(s string, value string) (string, any) {
			key := EnvKey(s, prefix)
			if listKeys[key] {
				return key, SplitListValue(value)
			}
			return key, value
		},
	})
}
