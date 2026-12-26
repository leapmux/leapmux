package cmd

import (
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// parseCJKFriendlyDelimiter implements parser.ParseDelimiterFunc using the
// markdown-cjk-friendly flanking rules. CommonMark requires whitespace around
// punctuation next to an emphasis or strikethrough delimiter; Chinese,
// Japanese, and Korean text omits that space (for example, "**굵게(bold)**은").
//
// The rules and the character ranges are adapted from
// github.com/tats-u/goldmark-cjk-friendly/v2 v2.0.3 (MIT). The library itself is
// impossible to use here, because it supports only goldmark v1. See
// scripts/license-overrides/extra/goldmark-cjk-friendly for its license.
func parseCJKFriendlyDelimiter(block text.Reader, minimum int, processor parser.DelimiterProcessor, pc parser.Context) ast.Node {
	before := block.PrecedingCharacter()
	line, segment := block.PeekLine()
	if len(line) == 0 {
		return nil
	}
	ch := line[0]
	if !processor.IsDelimiter(ch) {
		return nil
	}
	length := 0
	for length < len(line) && line[length] == ch {
		length++
	}
	if length < minimum {
		return nil
	}
	after := rune(' ')
	if length < len(line) {
		after = util.ToRune(line, length)
	}

	canOpen, canClose := cjkFriendlyFlanking(block, before, after, ch)
	node := parser.NewDelimiter(canOpen, canClose, length, ch, processor)
	node.Value = text.NewSingleLineValueFromSegment(segment.WithStop(segment.Start+length), block.Decoder())
	block.Advance(length)
	pc.PushDelimiter(node)
	return node
}

// cjkFriendlyFlanking determines whether a delimiter run of ch can open or
// close according to the markdown-cjk-friendly specification.
func cjkFriendlyFlanking(block text.Reader, before, after rune, ch byte) (canOpen, canClose bool) {
	beforePunct := util.IsPunctRune(before)
	beforeSpace := util.IsSpaceRune(before)
	afterPunct := util.IsPunctRune(after)
	afterSpace := util.IsSpaceRune(after)

	var (
		ambiguousCJKPunct bool
		hasTwoBefore      bool
	)
	if isNonEmojiGeneralPurposeVS(before) {
		if beforeBytes := utf8.RuneLen(before); beforeBytes >= 1 {
			_, pos := block.Position()
			source := block.Source()
			if pos.Start > beforeBytes {
				twoBefore, size := utf8.DecodeLastRune(source[:pos.Start-beforeBytes])
				if twoBefore != utf8.RuneError || size != 3 {
					hasTwoBefore = true
					ambiguousCJKPunct = isCJKAmbiguousPunctuation(twoBefore, before)
					beforePunct = util.IsPunctRune(twoBefore)
					before = twoBefore
				}
			}
		}
	}

	beforeCJK := ambiguousCJKPunct || isCJKRune(before) || (!hasTwoBefore && isIdeographicVS(before))
	afterCJK := isCJKRune(after)
	beforeNonCJKPunct := beforePunct && !beforeCJK
	afterNonCJKPunct := afterPunct && !afterCJK

	isLeft := !afterSpace && (!afterNonCJKPunct || beforeSpace || beforeCJK || beforeNonCJKPunct)
	isRight := !beforeSpace && (!beforeNonCJKPunct || afterSpace || afterCJK || afterNonCJKPunct)
	if ch == '_' {
		return isLeft && (!isRight || beforePunct), isRight && (!isLeft || afterPunct)
	}
	return isLeft, isRight
}

// isCJKRune reports whether r is a CJK character as defined by the
// markdown-cjk-friendly specification (Unicode 18 ranges).
func isCJKRune(r rune) bool {
	if r < 0x1100 {
		return false
	}
	return r <= 0x11ff ||
		r == 0x20a9 ||
		(0x2329 <= r && r <= 0x232a) ||
		(0x2630 <= r && r <= 0x2637) ||
		(0x268a <= r && r <= 0x268f) ||
		(0x2e80 <= r && r <= 0x2e99) ||
		(0x2e9b <= r && r <= 0x2ef3) ||
		(0x2f00 <= r && r <= 0x2fd5) ||
		(0x2ff0 <= r && r <= 0x303e) ||
		(0x3041 <= r && r <= 0x3096) ||
		(0x3099 <= r && r <= 0x30ff) ||
		(0x3105 <= r && r <= 0x312f) ||
		(0x3131 <= r && r <= 0x318e) ||
		(0x3190 <= r && r <= 0x31e5) ||
		(0x31ef <= r && r <= 0x321e) ||
		(0x3220 <= r && r <= 0x3247) ||
		(0x3250 <= r && r <= 0xa48c) ||
		(0xa490 <= r && r <= 0xa4c6) ||
		(0xa960 <= r && r <= 0xa97c) ||
		(0xac00 <= r && r <= 0xd7a3) ||
		(0xd7b0 <= r && r <= 0xd7c6) ||
		(0xd7cb <= r && r <= 0xd7fb) ||
		(0xf900 <= r && r <= 0xfaff) ||
		(0xfe10 <= r && r <= 0xfe19) ||
		(0xfe30 <= r && r <= 0xfe52) ||
		(0xfe54 <= r && r <= 0xfe66) ||
		(0xfe68 <= r && r <= 0xfe6b) ||
		(0xff01 <= r && r <= 0xffbe) ||
		(0xffc2 <= r && r <= 0xffc7) ||
		(0xffca <= r && r <= 0xffcf) ||
		(0xffd2 <= r && r <= 0xffd7) ||
		(0xffda <= r && r <= 0xffdc) ||
		(0xffe0 <= r && r <= 0xffe6) ||
		(0xffe8 <= r && r <= 0xffee) ||
		(0x16fe0 <= r && r <= 0x16fe4) ||
		(0x16ff0 <= r && r <= 0x16ff6) ||
		(0x17000 <= r && r <= 0x18cda) ||
		(0x18cff <= r && r <= 0x18d20) ||
		(0x18d80 <= r && r <= 0x18df2) ||
		(0x18e00 <= r && r <= 0x19191) ||
		(0x191a0 <= r && r <= 0x191d2) ||
		(0x1aff0 <= r && r <= 0x1aff3) ||
		(0x1aff5 <= r && r <= 0x1affb) ||
		(0x1affd <= r && r <= 0x1affe) ||
		(0x1b000 <= r && r <= 0x1b128) ||
		r == 0x1b132 ||
		(0x1b150 <= r && r <= 0x1b152) ||
		r == 0x1b155 ||
		(0x1b164 <= r && r <= 0x1b168) ||
		(0x1b170 <= r && r <= 0x1b2fb) ||
		(0x1d300 <= r && r <= 0x1d356) ||
		(0x1d360 <= r && r <= 0x1d376) ||
		r == 0x1f1ae ||
		r == 0x1f200 ||
		r == 0x1f202 ||
		(0x1f210 <= r && r <= 0x1f219) ||
		(0x1f21b <= r && r <= 0x1f22e) ||
		(0x1f230 <= r && r <= 0x1f231) ||
		r == 0x1f237 ||
		r == 0x1f23b ||
		(0x1f240 <= r && r <= 0x1f248) ||
		(0x1f260 <= r && r <= 0x1f265) ||
		r == 0x1f7da ||
		(0x20000 <= r && r <= 0x3fffd)
}

func isNonEmojiGeneralPurposeVS(r rune) bool {
	return 0xfe00 <= r && r <= 0xfe0e
}

func isIdeographicVS(r rune) bool {
	return 0xe0100 <= r && r <= 0xe01ef
}

func isCJKAmbiguousPunctuation(base, vs rune) bool {
	if vs != 0xfe01 {
		return false
	}
	return base == 0x2018 || base == 0x2019 || base == 0x201c || base == 0x201d
}
