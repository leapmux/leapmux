package config

import (
	"fmt"
	"strings"
	"testing"
	"time"

	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
)

// The configuration reference lists every option of the Hub with its flag and
// its default, and no option that the Hub does not have.
func TestConfigReferenceListsEveryHubOption(t *testing.T) {
	t.Parallel()
	type option struct{ flag, fallback string }
	documented := map[string]option{}
	for _, heading := range []string{"### Server options", "### Backend", "### SQLite (default)"} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, "Config key", "CLI flag", "Default") {
			key := testutil.FirstCodeSpan(row["Config key"])
			documented[key] = option{testutil.FirstCodeSpan(row["CLI flag"]), testutil.FirstCodeSpan(row["Default"])}
		}
	}
	// One table holds the options of all databases with the same driver.
	const prefixedKey = "Config key (`storage.<name>.*`)"
	for heading, backends := range map[string][]string{
		"### PostgreSQL, CockroachDB, and YugabyteDB": {"postgres", "cockroachdb", "yugabytedb"},
		"### MySQL and TiDB":                          {"mysql", "tidb"},
	} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, prefixedKey, "Default") {
			name := testutil.FirstCodeSpan(row[prefixedKey])
			for _, backend := range backends {
				documented["storage."+backend+"."+name] = option{
					flag:     "--storage-" + backend + "-" + strings.ReplaceAll(name, "_", "-"),
					fallback: testutil.FirstCodeSpan(row["Default"]),
				}
			}
		}
	}

	// The code states no fixed default for these, and the page gives the value
	// that the Hub then uses.
	computed := map[string]bool{
		"listen": true, "data_dir": true, "encryption_key_path": true, "storage.type": true, "storage.sqlite.path": true,
	}
	defined := map[string]option{}
	for _, fd := range NewFlags(LoadOptions{}).registered {
		if fd.koanfKey == "" {
			continue
		}
		fallback := fmt.Sprint(fd.value)
		if duration, ok := fd.value.(time.Duration); ok {
			fallback = internalconfig.FormatDuration(duration)
		}
		if computed[fd.koanfKey] {
			fallback = documented[fd.koanfKey].fallback
			assert.NotEmpty(t, fallback, "the page must give the default of %s", fd.koanfKey)
		}
		defined[fd.koanfKey] = option{"--" + fd.name, fallback}
	}
	assert.Equal(t, defined, documented)
}
