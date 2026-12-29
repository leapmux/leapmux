package yamlfile

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

type written struct {
	Name  string              `yaml:"name"`
	Items []map[string]string `yaml:"items,omitempty"`
}

func TestWrite(t *testing.T) {
	t.Parallel()
	got, err := Write(written{Name: "🚀 Release", Items: []map[string]string{
		{"check": "echo '👩‍👧'\necho b \n"}, {"😀": "true"}, {"long": strings.Repeat("word ", 40) + "end"},
	}})
	require.NoError(t, err)
	assert.Equal(t, `name: 🚀 Release
items:
  - check: |
      echo '👩‍👧'
      echo b `+`
  - 😀: "true"
  - long: `+strings.Repeat("word ", 40)+`end
`, string(got))
}

// The library must never write a private character of hideEmoji, in no text and next to no other character.
func TestWrite_EveryTextComesBackTheSame(t *testing.T) {
	t.Parallel()
	chars := []rune("ab \n\t#:'\"\\|>-!*&%@\r\x01\u0085\u00a0\u2028\ufeff\ue000\ue001\ue002\uf8ff한é🚀😀\U0010ffff")
	r := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		text := make([]rune, r.IntN(8))
		for i := range text {
			text[i] = chars[r.IntN(len(chars))]
		}
		want := written{Name: string(text), Items: []map[string]string{{"x": "🚀" + string(text)}, {"y" + string(text): string(text) + "\n"}}}
		file, err := Write(want)
		require.NoError(t, err)
		var got written
		require.NoError(t, yaml.Load(file, &got, yaml.WithV3Defaults()), "%q", file)
		require.Equal(t, want, got, "%q", file)
	}
}

// With every private character in use, the library writes the emoji as an escape. The value stays the same.
// A person edits a command in the file, so also a short one stands below its key.
func TestWrite_ABlock(t *testing.T) {
	t.Parallel()
	type file struct {
		Command Value[string] `yaml:"command"`
		Name    Value[string] `yaml:"name"`
		Absent  Value[string] `yaml:"absent,omitempty"`
	}
	data, err := Write(file{Command: BlockOf("! grep -q x y # z"), Name: Of("Disk")})
	require.NoError(t, err)
	assert.Equal(t, "command: |-\n  ! grep -q x y # z\nname: Disk\n", string(data))

	for _, text := range []string{"a", "a\n", "a\n\n", " a", "a \nb", "a\r\nb", "\t", "", "🚀 a", "a\u0007b"} {
		data, err := Write(file{Command: BlockOf(text), Name: Of("x")})
		require.NoError(t, err)
		var got Value[string]
		require.NoError(t, Read(data, func(o *Object) { got = Take[string](o, "command"); Take[string](o, "name") }), "%q", data)
		assert.Equal(t, text, got.V, "%q", data)
	}
}

func TestWrite_WithoutAFreePrivateCharacter(t *testing.T) {
	t.Parallel()
	var private strings.Builder
	for char := firstPrivateChar; char <= lastPrivateChar; char++ {
		private.WriteRune(char)
	}
	for _, gone := range []int{0, 1} {
		used := []rune(private.String())
		want := written{Name: "🚀😀", Items: []map[string]string{{"x": string(slices.Delete(used, 100, 100+gone))}}}
		file, err := Write(want)
		require.NoError(t, err)
		var got written
		require.NoError(t, yaml.Load(file, &got, yaml.WithV3Defaults()))
		assert.Equal(t, want, got)
		assert.Contains(t, string(file), `\U0001F680`, "the first character without a stand-in")
	}
}

func TestWrite_AnErrorOfTheLibrary(t *testing.T) {
	t.Parallel()
	_, err := Write(map[string]any{"x": func() {}})
	assert.Error(t, err)
}
