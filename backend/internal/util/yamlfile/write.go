package yamlfile

import (
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Write returns value as YAML. Each line of a text stands on a line of its own, except when YAML cannot keep one of its
// characters so, such as a carriage return. The text then stands in quotes with escapes.
func Write(value any) ([]byte, error) {
	var document yaml.Node
	if err := document.Dump(value, yaml.WithV3Defaults()); err != nil {
		return nil, err
	}
	original := hideEmoji(&document)
	data, err := yaml.Dump(&document, yaml.WithV3Defaults(), yaml.WithIndent(2), yaml.WithLineWidth(-1))
	if err != nil {
		return nil, err
	}
	return []byte(strings.Map(func(char rune) rune {
		if emoji, hidden := original[char]; hidden {
			return emoji
		}
		return char
	}, string(data))), nil
}

const (
	lastPlainChar    = '\uffff'
	firstPrivateChar = '\ue000'
	lastPrivateChar  = '\uf8ff'
)

// hideEmoji replaces each character above U+FFFF, such as an emoji, with a private character that stands nowhere in the
// document. It returns the original of each one. YAML allows these characters in every text, but the library writes a text
// with one of them as a single line of escapes. No option of the library changes this.
func hideEmoji(document *yaml.Node) (original map[rune]rune) {
	seen := map[rune]bool{}
	eachText(document, func(text *yaml.Node) {
		for _, char := range text.Value {
			seen[char] = true
		}
	})
	original, private := map[rune]rune{}, map[rune]rune{}
	free := firstPrivateChar
	for _, char := range slices.Sorted(maps.Keys(seen)) {
		if char <= lastPlainChar {
			continue
		}
		for seen[free] {
			free++
		}
		if free > lastPrivateChar {
			break // The library then writes the rest as escapes.
		}
		original[free], private[char] = char, free
		free++
	}
	eachText(document, func(text *yaml.Node) {
		if strings.HasPrefix(text.Value, "\ufeff") {
			return // The library writes every character of such a text as an escape, also a private one.
		}
		hidden := strings.Map(func(char rune) rune {
			if stand, ok := private[char]; ok {
				return stand
			}
			return char
		}, text.Value)
		if hidden != text.Value {
			// The style is the one with the escapes. Without a style, the library chooses the best one again.
			text.Value, text.Style = hidden, 0
		}
	})
	return original
}

func eachText(node *yaml.Node, visit func(*yaml.Node)) {
	if node.Kind == yaml.ScalarNode {
		visit(node)
	}
	for _, child := range node.Content {
		eachText(child, visit)
	}
}
