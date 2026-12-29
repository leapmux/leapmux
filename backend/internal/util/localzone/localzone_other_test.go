//go:build !windows

package localzone

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemName(t *testing.T) {
	t.Parallel()
	const unset = "(unset)"
	for name, tc := range map[string]struct {
		tz        string
		localtime []string // nil: the file does not exist.
		timezone  string   // Empty: the file does not exist.
		want      string   // Empty: nobody can tell.
	}{
		"a link of macOS":               {unset, []string{"/var/db/timezone/zoneinfo/Asia/Seoul", ""}, "", "Asia/Seoul"},
		"a link of Linux":               {unset, []string{"../usr/share/zoneinfo/Europe/Berlin", ""}, "", "Europe/Berlin"},
		"a zone of three parts":         {unset, []string{"/usr/share/zoneinfo/America/Argentina/Ushuaia", ""}, "", "America/Argentina/Ushuaia"},
		"a database with a variant":     {unset, []string{"/usr/share/zoneinfo/posix/Asia/Tokyo", ""}, "", "Asia/Tokyo"},
		"a link to another link":        {unset, []string{"/etc/static/localtime", "/nix/store/x/share/zoneinfo/Asia/Tokyo"}, "", "Asia/Tokyo"},
		"a copy of the rules":           {unset, []string{"", "/etc/localtime"}, "Asia/Seoul\n", "Asia/Seoul"},
		"a copy without a name":         {unset, []string{"", "/etc/localtime"}, "", ""},
		"a copy with a wrong name":      {unset, []string{"", "/etc/localtime"}, "Mars/Base\n", ""},
		"no zone":                       {unset, nil, "", "UTC"},
		"the variable":                  {"Asia/Seoul", []string{"/usr/share/zoneinfo/Europe/Berlin", ""}, "", "Asia/Seoul"},
		"the variable with a colon":     {":Asia/Seoul", nil, "", "Asia/Seoul"},
		"an empty variable":             {"", []string{"/usr/share/zoneinfo/Europe/Berlin", ""}, "", "UTC"},
		"a variable that nobody knows":  {"Mars/Base", []string{"/usr/share/zoneinfo/Europe/Berlin", ""}, "", "UTC"},
		"a variable with a path":        {"/usr/share/zoneinfo/Asia/Seoul", nil, "", "Asia/Seoul"},
		"a variable with another path":  {"/opt/rules", nil, "", ""},
		"a variable with the localtime": {"/etc/localtime", []string{"/usr/share/zoneinfo/Europe/Berlin", ""}, "", "Europe/Berlin"},
	} {
		s := system{
			lookupEnv: func(key string) (string, bool) {
				assert.Equal(t, "TZ", key)
				return tc.tz, tc.tz != unset
			},
			resolve: func(path string) ([]string, error) {
				if tc.localtime == nil {
					return nil, fs.ErrNotExist
				}
				return tc.localtime, nil
			},
			readFile: func(string) ([]byte, error) {
				if tc.timezone == "" {
					return nil, fs.ErrNotExist
				}
				return []byte(tc.timezone), nil
			},
		}
		got, err := s.name()
		assert.Equal(t, tc.want, got, name)
		if tc.want == "" {
			require.ErrorIs(t, err, errUnknown, name)
		} else {
			require.NoError(t, err, name)
		}
	}
}
