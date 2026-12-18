package ohmypi

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Each field appears once, at its first control. Later radio/checkbox options
// extend optionsEnd past any context blocks between that field's options.
type askHTMLFormBlock struct {
	field *askHTMLField
	// text is the block as omp states it to a host that cannot draw the form
	// (`blockText`), and markdown is the block as the questions and the form
	// show it (ask_markdown.go).
	text, markdown string
	isText         bool
	optionsEnd     int
	// picture is an image or an inline svg, and nil for any other block.
	picture *askHTMLPicture
}

// askTextBlock is a block of text, such as a paragraph or a caption.
func askTextBlock(text askStyledText) *askHTMLFormBlock {
	return &askHTMLFormBlock{text: text.plain(), markdown: text.markdown(), isText: true}
}

// contextPart is the block as a part of a context. A picture outside a card
// becomes askPictureNotice.
func (block *askHTMLFormBlock) contextPart() askContextPart {
	if block.picture != nil {
		return askTextPart(askPictureNotice)
	}
	return askContextPart{text: block.text, markdown: block.markdown}
}

// askHTMLPicture is the picture of a block: the source of an <img>, or the
// node of an inline <svg>, with its alternative text.
type askHTMLPicture struct {
	src, alt string
	svg      *html.Node
}

// read reads the picture, with the pictures that the Worker loaded for the
// form's cards, and refuses one that the form cannot draw with the reason.
func (picture *askHTMLPicture) read(loaded map[string]askLoadedPicture) (askPicture, error) {
	if picture.svg != nil {
		document, err := askInlineSVG(picture.svg)
		if err != nil {
			return askPicture{}, err
		}
		return askPictureOf(askSVGType, document, picture.alt)
	}
	if askDataSource(picture.src) {
		return readAskPicture(picture.src, picture.alt)
	}
	switch entry, ok := loaded[picture.src]; {
	case !ok:
		return askPicture{}, errors.New("the picture did not load")
	case entry.Error != "":
		return askPicture{}, errors.New(entry.Error)
	default:
		return readAskPicture(entry.URL, picture.alt)
	}
}

// askPictureFailureNote stands in the context of a card for a picture that
// the form cannot show, with the reason, as omp's own form shows a picture
// that does not load ("couldn't load", html-form.tsx, omp 19.6.0).
func askPictureFailureNote(alt string, reason error) string {
	because := strings.TrimSuffix(reason.Error(), ".")
	if alt = askOneLine(alt); alt != "" {
		return fmt.Sprintf(`[LeapMux cannot show the picture "%s": %s.]`, alt, because)
	}
	return fmt.Sprintf("[LeapMux cannot show a picture here: %s.]", because)
}

// askPictureNotice stands in the context of a field for a picture of the form
// outside a card, which neither the questions nor the form draw.
const askPictureNotice = "[The form shows a picture here that LeapMux does not show.]"

type askHTMLSection struct {
	// title is the text of the section's <legend>.
	title  askStyledText
	blocks []*askHTMLFormBlock
}

type askHTMLGroup struct {
	field   *askHTMLField
	section *askHTMLSection
	block   *askHTMLFormBlock
}

// Repeated labels and markup can exceed the input size. Stop retaining them
// before compiling duplicate labels or encoding the complete control request.
func (reader *askHTMLReader) retainMetadata(parts ...string) bool {
	for _, part := range parts {
		if len(part) > reader.metadataLeft {
			reader.err = fmt.Errorf("the ask form metadata exceeds the Worker message limit")
			return false
		}
		reader.metadataLeft -= len(part)
	}
	return true
}

func (reader *askHTMLReader) startSection(title askStyledText) {
	if reader.section != nil && len(reader.section.title) == 0 && len(reader.section.blocks) == 0 {
		reader.section.title = title
		return
	}
	reader.section = &askHTMLSection{title: title}
	reader.sections = append(reader.sections, reader.section)
}

func (reader *askHTMLReader) addField(field *askHTMLField) *askHTMLFormBlock {
	block := &askHTMLFormBlock{field: field}
	reader.section.blocks = append(reader.section.blocks, block)
	return block
}

// form reads the named fields and the named cards of the form. A field or a
// card without a name submits nothing, so the form asks neither.
func (reader *askHTMLReader) form() (askForm, error) {
	fields, err := reader.fields()
	if err != nil {
		return askForm{}, err
	}
	cards, err := reader.formCards()
	if err != nil {
		return askForm{}, err
	}
	names := make(map[string]struct{}, len(fields)+len(cards))
	for _, field := range fields {
		names[field.id()] = struct{}{}
	}
	for _, card := range cards {
		if _, duplicate := names[card.ID]; duplicate {
			return askForm{}, fmt.Errorf("the ask form repeats a field name across independent controls")
		}
		names[card.ID] = struct{}{}
	}
	return askForm{fields: fields, cards: cards}, nil
}

// fieldQuestions and fieldContexts in the native form data module derive both
// values from the same parsed blocks. Captions affect questions; section titles
// and surrounding context retain their native paragraph boundaries.
func (reader *askHTMLReader) fields() ([]askField, error) {
	var fields []askField
	indices := make(map[*askHTMLField]int)
	seen := make(map[string]struct{})
	for _, section := range reader.sections {
		caption := ""
		for _, block := range section.blocks {
			if block.field == nil {
				caption = ""
				if block.isText {
					caption = block.text
				}
				continue
			}
			field := block.field
			if field.name != "" {
				if _, duplicate := seen[field.name]; duplicate {
					return nil, fmt.Errorf("the ask form repeats a field name across independent controls")
				}
				seen[field.name] = struct{}{}
				var read askField
				if field.text != nil {
					text, err := field.textField(caption, section.title.plain())
					if err != nil {
						return nil, err
					}
					read.text = &text
				} else {
					question, err := field.question(caption, section.title.plain())
					if err != nil {
						return nil, err
					}
					read.choice = &question
				}
				if read.choice != nil && !reader.retainMetadata(read.choice.Header) {
					return nil, reader.err
				}
				if !reader.retainMetadata(read.id(), read.question()) {
					return nil, reader.err
				}
				indices[field] = len(fields)
				fields = append(fields, read)
			}
			caption = ""
		}
	}

	contexts := make([]askContext, len(fields))
	appendContext := func(index int, part askContextPart) bool {
		if len(contexts[index]) > 0 && !reader.retainMetadata("\n\n") {
			return false
		}
		if !reader.retainMetadata(part.markdown) {
			return false
		}
		contexts[index] = append(contexts[index], part)
		return true
	}
	var pending []askContextPart
	last := -1
	for _, section := range reader.sections {
		if title := section.title.trim(); len(title) > 0 {
			pending = append(pending, askContextPart{text: title.plain(), markdown: title.markdown()})
		}
		owner, ownerEnd := -1, 0
		for index, block := range section.blocks {
			if block.field != nil {
				if block.field.name == "" {
					continue
				}
				fieldIndex := indices[block.field]
				for _, part := range pending {
					if askOneLine(part.text) != fields[fieldIndex].question() {
						if !appendContext(fieldIndex, part) {
							return nil, reader.err
						}
					}
				}
				pending = nil
				last, owner, ownerEnd = fieldIndex, fieldIndex, block.optionsEnd
				for later := index + 1; later < ownerEnd; later++ {
					if field := section.blocks[later].field; field != nil && field.name != "" {
						ownerEnd = 0
						break
					}
				}
				continue
			}
			part := block.contextPart()
			if strings.TrimFunc(part.text, askHTMLSpace) == "" {
				continue
			}
			if owner >= 0 && index < ownerEnd {
				if !appendContext(owner, part) {
					return nil, reader.err
				}
			} else {
				pending = append(pending, part)
			}
		}
	}
	if last >= 0 {
		for _, part := range pending {
			if !appendContext(last, part) {
				return nil, reader.err
			}
		}
	}
	for index := range fields {
		fields[index].setContext(contexts[index])
	}
	return fields, nil
}

// admitPicture counts a picture of a card against the limits of the form:
// askPictureMaxPixels for the pictures of the form together, and the message
// limit. It refuses a picture beyond either limit, and counts nothing for it.
func (reader *askHTMLReader) admitPicture(picture askPicture) error {
	pixels := picture.pixels()
	if pixels > reader.pixelsLeft {
		return fmt.Errorf("the pictures of the form exceed %d pixels together", askPictureMaxPixels)
	}
	size := len(picture.Data) + len(picture.Alt)
	if size > reader.metadataLeft {
		return errors.New("the pictures of the form exceed the Worker message limit")
	}
	reader.pixelsLeft -= pixels
	reader.metadataLeft -= size
	return nil
}

// formCards reads each named card (`cardQuestion` and `cardContext`). A card
// asks its first text block, else the alternative text of its first picture,
// else its name. Its other text blocks are its context, and its pictures go
// to the form, which draws them (readAskPicture).
//
// A picture that the form cannot show, because it did not load, the form
// cannot draw it, or it exceeds a limit of the form, leaves a note in the
// context in its place that states why, as omp's own form shows a picture
// that does not load. The card still asks its question.
func (reader *askHTMLReader) formCards() ([]askCard, error) {
	var cards []askCard
	for _, card := range reader.cards {
		if card.name == "" {
			continue
		}
		title := -1
		var context askContext
		var pictures []askPicture
		for index, block := range card.blocks {
			if picture := block.picture; picture != nil {
				read, err := picture.read(reader.loaded)
				if err == nil {
					err = reader.admitPicture(read)
				}
				if err != nil {
					context = append(context, askTextPart(askPictureFailureNote(picture.alt, err)))
					continue
				}
				pictures = append(pictures, read)
				continue
			}
			if title < 0 && block.isText {
				title = index
				continue
			}
			if strings.TrimFunc(block.text, askHTMLSpace) != "" {
				context = append(context, block.contextPart())
			}
		}
		question := card.name
		if title >= 0 {
			question = askOneLine(card.blocks[title].text)
		} else if index := slices.IndexFunc(card.blocks, func(block *askHTMLFormBlock) bool {
			return block.picture != nil && askOneLine(block.picture.alt) != ""
		}); index >= 0 {
			question = askOneLine(card.blocks[index].picture.alt)
		}
		read := askCard{ID: card.name, Question: question, Context: context, Yes: card.yes, No: card.no, Pictures: pictures}
		if !reader.retainMetadata(read.ID, read.Question, read.Context.markdown(), read.Yes, read.No) {
			return nil, reader.err
		}
		cards = append(cards, read)
	}
	return cards, nil
}
