package id

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGenerate_Length(t *testing.T) {
	id := Generate()
	assert.Equal(t, 48, GeneratedLength)
	assert.Len(t, id, GeneratedLength)
}

func TestGenerate_ValidCharacters(t *testing.T) {
	valid := regexp.MustCompile(`^[A-Za-z0-9]+$`)
	id := Generate()
	assert.True(t, valid.MatchString(id), "id contains invalid characters: %q", id)
}

func TestIsGenerated(t *testing.T) {
	t.Parallel()
	value := Generate()
	assert.True(t, IsGenerated(value))
	for _, invalid := range []string{"", value[1:], value + "a", value[1:] + "_", value[:46] + "é"} {
		assert.False(t, IsGenerated(invalid))
	}
}

func TestGenerate_Unique(t *testing.T) {
	a := Generate()
	b := Generate()
	assert.NotEqual(t, a, b, "two consecutive calls produced the same ID")
}

func TestShort_Length(t *testing.T) {
	assert.Len(t, Short(), 13)
}

func TestShort_ValidCharacters(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z0-9]+$`)
	for range 100 {
		s := Short()
		assert.True(t, valid.MatchString(s), "short id contains invalid characters: %q", s)
	}
}

func TestShort_Unique(t *testing.T) {
	seen := make(map[string]bool, 1000)
	for range 1000 {
		s := Short()
		assert.False(t, seen[s], "Short repeated %q", s)
		seen[s] = true
	}
}

func TestDerive(t *testing.T) {
	t.Parallel()
	first := Derive("send", "agent", "text")
	assert.True(t, IsGenerated(first))
	assert.Equal(t, first, Derive("send", "agent", "text"))
	for name, other := range map[string]string{
		"another domain":              Derive("open", "agent", "text"),
		"another part":                Derive("send", "agent", "texts"),
		"the same letters, cut apart": Derive("send", "agentt", "ext"),
		"one part that holds both":    Derive("send", "agent:4:text"),
		"an empty part":               Derive("send", "agent", "text", ""),
	} {
		assert.NotEqual(t, first, other, name)
	}
}
