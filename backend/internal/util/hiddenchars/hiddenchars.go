// Package hiddenchars finds the characters that no screen shows, although a model and a shell read them, and the ones
// that change the order of the text around them. With them, a text says something else than what the user sees.
//
// showHiddenCharacters in the app follows the same rule, and testdata/hidden_characters_conformance.json holds the cases
// of both.
package hiddenchars

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Replace returns text with the result of replacement in the place of each hidden character. A hidden character stays
// where an emoji or a word needs it. A chain of them can carry a message, so at most one of it stays.
func Replace(text string, replacement func(rune) string) string {
	var out strings.Builder
	runes := []rune(text)
	for i, r := range runes {
		if IsHidden(r) && !isPartOfPicture(runes, i) {
			out.WriteString(replacement(r))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// Sign is the form in which the app and the command line show a hidden character, such as \u{202e}.
func Sign(r rune) string { return fmt.Sprintf(`\u{%x}`, r) }

// IsHidden reports whether r has no picture of its own, or changes the order of the text around it. A line feed and a
// tab are visible.
func IsHidden(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case unicode.IsControl(r), unicode.In(r, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
		return true
	default:
		// The other format characters have a picture: the number signs, and the controls that arrange hieroglyphs.
		return unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r) && !unicode.Is(unicode.Egyptian_Hieroglyphs, r)
	}
}

// brailleBlank is the letter of Braille without a dot. It is no space, and it looks like one.
const brailleBlank = 0x2800

// IsWordSpace reports whether r looks like a space, although a shell takes it for a part of a word, such as a no-break
// space. In prose, it is an ordinary part of the text.
func IsWordSpace(r rune) bool {
	return r != ' ' && unicode.Is(unicode.Zs, r) || r == brailleBlank
}

const (
	zeroWidthNonJoiner = 0x200c
	zeroWidthJoiner    = 0x200d
	textSelector       = 0xfe0e
	emojiSelector      = 0xfe0f
	keycapMark         = 0x20e3
)

// joiningScripts are the scripts in which a joiner changes how the letters beside it look.
var joiningScripts = []*unicode.RangeTable{
	unicode.Arabic, unicode.Syriac, unicode.Nko, unicode.Mongolian, unicode.Adlam, unicode.Devanagari, unicode.Bengali,
	unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam,
	unicode.Sinhala, unicode.Khmer, unicode.Myanmar,
}

// isPartOfPicture reports whether the hidden character at index i belongs to what the reader sees: to an emoji, to a
// keycap, to a variant of a Han character, or to a word of a script that uses joiners.
func isPartOfPicture(runes []rune, i int) bool {
	before, after := runes[:i], runes[i+1:]
	if len(before) == 0 {
		return false
	}
	last := before[len(before)-1]
	switch r := runes[i]; {
	case r == zeroWidthJoiner && len(after) > 0 && unicode.Is(pictographs, after[0]) && endsWithEmoji(before):
		return true
	case r == zeroWidthNonJoiner || r == zeroWidthJoiner:
		return len(after) > 0 && isJoiningLetter(after[0]) && endsWithJoiningLetter(before)
	case unicode.Is(unicode.Han, last):
		return r >= 0xfe00 && r <= 0xfe0f || r >= 0xe0100 && r <= 0xe01ef
	case r == emojiSelector && len(after) > 0 && after[0] == keycapMark && strings.ContainsRune("#*0123456789", last):
		return true
	case r == textSelector || r == emojiSelector:
		return endsWithPictograph(before)
	default:
		return false
	}
}

// isJoiningLetter reports whether r is a letter or a mark that a joiner changes. Mongolian and Khmer also have marks
// without a picture. Such a mark goes away itself, so it holds no joiner.
func isJoiningLetter(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M) && unicode.In(r, joiningScripts...) && !IsHidden(r)
}

// endsWithJoiningLetter looks behind the marks that no script owns, such as the vowel marks of Arabic.
func endsWithJoiningLetter(runes []rune) bool {
	for _, r := range slices.Backward(runes) {
		if isJoiningLetter(r) {
			return true
		}
		if !unicode.Is(unicode.M, r) {
			return false
		}
	}
	return false
}

// endsWithEmoji reports whether runes end with a pictograph, with or without its skin tone and one variation selector.
func endsWithEmoji(runes []rune) bool {
	if last := runes[len(runes)-1]; last == textSelector || last == emojiSelector {
		runes = runes[:len(runes)-1]
	}
	return endsWithPictograph(runes)
}

// endsWithPictograph reports whether runes end with a pictograph, with or without its skin tone.
func endsWithPictograph(runes []rune) bool {
	if n := len(runes); n > 1 && unicode.Is(skinTones, runes[n-1]) {
		runes = runes[:n-1]
	}
	return len(runes) > 0 && unicode.Is(pictographs, runes[len(runes)-1])
}

// skinTones is the property Emoji_Modifier of Unicode.
var skinTones = &unicode.RangeTable{R32: []unicode.Range32{{0x1F3FB, 0x1F3FF, 1}}}

// pictographs is the property Extended_Pictographic of Unicode 17, which the package unicode does not have.
var pictographs = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x00A9, 0x00A9, 1}, {0x00AE, 0x00AE, 1}, {0x203C, 0x203C, 1}, {0x2049, 0x2049, 1}, {0x2122, 0x2122, 1},
		{0x2139, 0x2139, 1}, {0x2194, 0x2199, 1}, {0x21A9, 0x21AA, 1}, {0x231A, 0x231B, 1}, {0x2328, 0x2328, 1},
		{0x23CF, 0x23CF, 1}, {0x23E9, 0x23F3, 1}, {0x23F8, 0x23FA, 1}, {0x24C2, 0x24C2, 1}, {0x25AA, 0x25AB, 1},
		{0x25B6, 0x25B6, 1}, {0x25C0, 0x25C0, 1}, {0x25FB, 0x25FE, 1}, {0x2600, 0x2604, 1}, {0x260E, 0x260E, 1},
		{0x2611, 0x2611, 1}, {0x2614, 0x2615, 1}, {0x2618, 0x2618, 1}, {0x261D, 0x261D, 1}, {0x2620, 0x2620, 1},
		{0x2622, 0x2623, 1}, {0x2626, 0x2626, 1}, {0x262A, 0x262A, 1}, {0x262E, 0x262F, 1}, {0x2638, 0x263A, 1},
		{0x2640, 0x2640, 1}, {0x2642, 0x2642, 1}, {0x2648, 0x2653, 1}, {0x265F, 0x2660, 1}, {0x2663, 0x2663, 1},
		{0x2665, 0x2666, 1}, {0x2668, 0x2668, 1}, {0x267B, 0x267B, 1}, {0x267E, 0x267F, 1}, {0x2692, 0x2697, 1},
		{0x2699, 0x2699, 1}, {0x269B, 0x269C, 1}, {0x26A0, 0x26A1, 1}, {0x26A7, 0x26A7, 1}, {0x26AA, 0x26AB, 1},
		{0x26B0, 0x26B1, 1}, {0x26BD, 0x26BE, 1}, {0x26C4, 0x26C5, 1}, {0x26C8, 0x26C8, 1}, {0x26CE, 0x26CF, 1},
		{0x26D1, 0x26D1, 1}, {0x26D3, 0x26D4, 1}, {0x26E9, 0x26EA, 1}, {0x26F0, 0x26F5, 1}, {0x26F7, 0x26FA, 1},
		{0x26FD, 0x26FD, 1}, {0x2702, 0x2702, 1}, {0x2705, 0x2705, 1}, {0x2708, 0x270D, 1}, {0x270F, 0x270F, 1},
		{0x2712, 0x2712, 1}, {0x2714, 0x2714, 1}, {0x2716, 0x2716, 1}, {0x271D, 0x271D, 1}, {0x2721, 0x2721, 1},
		{0x2728, 0x2728, 1}, {0x2733, 0x2734, 1}, {0x2744, 0x2744, 1}, {0x2747, 0x2747, 1}, {0x274C, 0x274C, 1},
		{0x274E, 0x274E, 1}, {0x2753, 0x2755, 1}, {0x2757, 0x2757, 1}, {0x2763, 0x2764, 1}, {0x2795, 0x2797, 1},
		{0x27A1, 0x27A1, 1}, {0x27B0, 0x27B0, 1}, {0x27BF, 0x27BF, 1}, {0x2934, 0x2935, 1}, {0x2B05, 0x2B07, 1},
		{0x2B1B, 0x2B1C, 1}, {0x2B50, 0x2B50, 1}, {0x2B55, 0x2B55, 1}, {0x3030, 0x3030, 1}, {0x303D, 0x303D, 1},
		{0x3297, 0x3297, 1}, {0x3299, 0x3299, 1},
	},
	R32: []unicode.Range32{
		{0x1F004, 0x1F004, 1}, {0x1F02C, 0x1F02F, 1}, {0x1F094, 0x1F09F, 1}, {0x1F0AF, 0x1F0B0, 1}, {0x1F0C0, 0x1F0C0, 1},
		{0x1F0CF, 0x1F0D0, 1}, {0x1F0F6, 0x1F0FF, 1}, {0x1F170, 0x1F171, 1}, {0x1F17E, 0x1F17F, 1}, {0x1F18E, 0x1F18E, 1},
		{0x1F191, 0x1F19A, 1}, {0x1F1AE, 0x1F1E5, 1}, {0x1F201, 0x1F20F, 1}, {0x1F21A, 0x1F21A, 1}, {0x1F22F, 0x1F22F, 1},
		{0x1F232, 0x1F23A, 1}, {0x1F23C, 0x1F23F, 1}, {0x1F249, 0x1F25F, 1}, {0x1F266, 0x1F321, 1}, {0x1F324, 0x1F393, 1},
		{0x1F396, 0x1F397, 1}, {0x1F399, 0x1F39B, 1}, {0x1F39E, 0x1F3F0, 1}, {0x1F3F3, 0x1F3F5, 1}, {0x1F3F7, 0x1F3FA, 1},
		{0x1F400, 0x1F4FD, 1}, {0x1F4FF, 0x1F53D, 1}, {0x1F549, 0x1F54E, 1}, {0x1F550, 0x1F567, 1}, {0x1F56F, 0x1F570, 1},
		{0x1F573, 0x1F57A, 1}, {0x1F587, 0x1F587, 1}, {0x1F58A, 0x1F58D, 1}, {0x1F590, 0x1F590, 1}, {0x1F595, 0x1F596, 1},
		{0x1F5A4, 0x1F5A5, 1}, {0x1F5A8, 0x1F5A8, 1}, {0x1F5B1, 0x1F5B2, 1}, {0x1F5BC, 0x1F5BC, 1}, {0x1F5C2, 0x1F5C4, 1},
		{0x1F5D1, 0x1F5D3, 1}, {0x1F5DC, 0x1F5DE, 1}, {0x1F5E1, 0x1F5E1, 1}, {0x1F5E3, 0x1F5E3, 1}, {0x1F5E8, 0x1F5E8, 1},
		{0x1F5EF, 0x1F5EF, 1}, {0x1F5F3, 0x1F5F3, 1}, {0x1F5FA, 0x1F64F, 1}, {0x1F680, 0x1F6C5, 1}, {0x1F6CB, 0x1F6D2, 1},
		{0x1F6D5, 0x1F6E5, 1}, {0x1F6E9, 0x1F6E9, 1}, {0x1F6EB, 0x1F6F0, 1}, {0x1F6F3, 0x1F6FF, 1}, {0x1F7DA, 0x1F7FF, 1},
		{0x1F80C, 0x1F80F, 1}, {0x1F848, 0x1F84F, 1}, {0x1F85A, 0x1F85F, 1}, {0x1F888, 0x1F88F, 1}, {0x1F8AE, 0x1F8AF, 1},
		{0x1F8BC, 0x1F8BF, 1}, {0x1F8C2, 0x1F8CF, 1}, {0x1F8D9, 0x1F8FF, 1}, {0x1F90C, 0x1F93A, 1}, {0x1F93C, 0x1F945, 1},
		{0x1F947, 0x1F9FF, 1}, {0x1FA58, 0x1FA5F, 1}, {0x1FA6E, 0x1FAFF, 1}, {0x1FC00, 0x1FFFD, 1},
	},
	LatinOffset: 2,
}
