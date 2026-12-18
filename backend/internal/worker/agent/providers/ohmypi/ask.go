package ohmypi

import (
	"slices"
	"strconv"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The question bridge of the `ask` tool.
//
// omp's `ask` tool takes one HTML form. In RPC mode, omp asks the whole form in
// one `form` dialog and reads the answer as the form's data: one entry for each
// control name (`requestRpcFormDialog` and `parseFormDialogResponse`, omp
// 19.6.0). The Worker publishes that dialog as omp sent it (publishDialog).
//
// ReadControlRequest reads a form whose named fields are all choice fields as
// questions, and any other form as the form of an elicitation, whole
// (ask_elicitation.go): its text fields, its choice fields, and the cards of
// its swipe deck. AnswerControlRequest builds the form data from the reader's
// decision. A form that the Worker cannot read as omp reads it, such as a
// form beyond the message limit, reads as an unrecognized request. A card
// whose picture the form cannot draw shows a note in its place instead
// (formCards).

// askForm is what an `ask` form asks: its named fields in form order, and the
// named cards of its swipe decks.
type askForm struct {
	fields []askField
	cards  []askCard
}

// empty reports a form that asks nothing.
func (form askForm) empty() bool {
	return len(form.fields) == 0 && len(form.cards) == 0
}

// choiceQuestions returns the questions of a form whose fields are all choice
// fields and that asks no card, and false for any other form.
func (form askForm) choiceQuestions() ([]askQuestion, bool) {
	if len(form.cards) > 0 {
		return nil, false
	}
	questions := make([]askQuestion, 0, len(form.fields))
	for _, field := range form.fields {
		if field.choice == nil {
			return nil, false
		}
		questions = append(questions, *field.choice)
	}
	return questions, true
}

// askField is one named field of a form: a choice field or a text field.
type askField struct {
	choice *askQuestion
	text   *askTextField
}

func (field askField) id() string {
	if field.text != nil {
		return field.text.ID
	}
	return field.choice.ID
}

func (field askField) question() string {
	if field.text != nil {
		return field.text.Question
	}
	return field.choice.Question
}

func (field askField) setContext(context askContext) {
	if field.text != nil {
		field.text.Context = context
		return
	}
	field.choice.Context = context
}

// askContext is the text of a form around a field or on a card, in form
// order.
type askContext []askContextPart

// askContextPart is one block of a context in its two forms: the text that
// omp states to a host that cannot draw the form (`blockText`, omp 19.6.0),
// which the reader compares and trims, and the Markdown that the questions
// and the form show (ask_markdown.go).
type askContextPart struct {
	text     string
	markdown string
}

// askTextPart is a part of plain text, such as a title or a note.
func askTextPart(text string) askContextPart {
	return askContextPart{text: text, markdown: askMarkdownText(text)}
}

// markdown is the context as the Markdown that the questions and the form
// show: its parts between blank lines.
func (context askContext) markdown() string {
	parts := make([]string, len(context))
	for index, part := range context {
		parts[index] = part.markdown
	}
	return strings.Join(parts, "\n\n")
}

// askTextField is one text field of an `ask` form: an <input> of a text
// type, or a <textarea>. omp reads its answer as text, and as a number for a
// `number` or a `range` input (`textValue`).
type askTextField struct {
	// ID is the field's control name.
	ID       string
	Question string
	Context  askContext
	// InputType is the lowercase <input type>, or "textarea".
	InputType string
	// Value is the text that the form fills in, and Placeholder the hint
	// that it shows while the field is empty.
	Value       string
	Placeholder string
	Required    bool
	// Min and Max limit a number. MinLength and MaxLength limit the length of
	// the text. Each is nil when the form states none.
	Min, Max, MinLength, MaxLength *float64
}

// numeric reports a field whose answer omp reads as a number.
func (field askTextField) numeric() bool {
	return field.InputType == "number" || field.InputType == "range"
}

// askCard is one named card of a <booldeck> swipe deck: a question that the
// reader answers with its yes or its no label, or skips. omp reads the
// answer as true or false, and no entry for a skip.
type askCard struct {
	// ID is the card's name.
	ID       string
	Question string
	Context  askContext
	Yes, No  string
	// Pictures are the pictures that the card shows, in its order.
	Pictures []askPicture
}

// askQuestion is one choice field of an `ask` form: a radio group, a checkbox
// group, a lone checkbox, or a <select>.
type askQuestion struct {
	// ID is the field's control name, under which omp reads the field's answer.
	ID       string
	Question string
	// Context is the text of the form around the field.
	Context askContext
	Header  string
	// Options holds each option that the reader can choose: the field's
	// options without the disabled ones.
	Options []askOption
	// Multi states that the reader chooses any number of options: a checkbox
	// or a multiple <select>.
	Multi bool
	// Required states that the field needs an answer.
	Required bool
	// AllowEmpty states that the field takes an answer of no option: a
	// checkbox group that is not required.
	AllowEmpty bool
	// AllowCustomText states that omp offers the field's free-text "Other"
	// answer: a radio or checkbox group of two or more options, none of whose
	// labels starts with "Other".
	AllowCustomText bool
	// InitialSelections holds the Value of each option that the form checks,
	// the disabled ones included.
	InitialSelections []string
	// nativeValues holds the HTML value of each option of the field by its
	// index, the disabled options included.
	nativeValues []string
	// array states that omp reads the answer as an array of values: a checkbox
	// group or a multiple <select> of two or more options (`isArrayChoice`).
	// omp reads one string for every other field.
	array bool
}

// askOption is one option of a question.
type askOption struct {
	// Value identifies the option in a decision: its index in the field.
	Value string
	// Label is the option's text on one line. A repeated label takes a
	// numbered suffix, so each label of a question is unique.
	Label string
	// DisplayLabel, Description and Preview are the structured presentation
	// that the option's <label> markup states: its title, the text beside the
	// title, and the code that it quotes. An empty DisplayLabel states no
	// title other than Label.
	DisplayLabel string
	Description  string
	Preview      string
}

// offers reports whether the reader can choose the option of value.
func (q askQuestion) offers(value string) bool {
	return slices.ContainsFunc(q.Options, func(option askOption) bool { return option.Value == value })
}

// initialValues returns the Value of each option that the form checks and the
// reader can choose, the first one alone when the field takes one option.
func (q askQuestion) initialValues() []string {
	var selected []string
	for _, value := range q.InitialSelections {
		if q.offers(value) && !slices.Contains(selected, value) {
			selected = append(selected, value)
		}
	}
	if !q.Multi && len(selected) > 1 {
		selected = selected[:1]
	}
	return selected
}

// askFormData builds the form data that answers a form of questions from the
// reader's decision: one entry for each field that the reader answered.
// QuestionDecisionOf already checked the decision against the questions that
// ReadControlRequest stated for the same form.
func askFormData(questions []askQuestion, decision *leapmuxv1.QuestionDecision) (map[string]any, error) {
	data := make(map[string]any, len(questions))
	for i, question := range questions {
		value, present, err := question.formValue(i+1, agent.QuestionAnswerAt(decision, i))
		if err != nil {
			return nil, err
		}
		if present {
			data[question.ID] = value
		}
	}
	return data, nil
}

// formValue returns the form data entry of question n for one answer, and
// false when the field takes no entry: a single choice that the reader left
// empty. QuestionDecisionOf already holds the answer to the question's own
// options, its count of choices, and its permission for typed text.
//
// omp reads an entry that no option value matches as the field's "Other" text
// (`parseFormChoice`). Typed text that equals the value of an option would
// select that option instead, or fail on a disabled one, so it is refused.
func (q askQuestion) formValue(n int, answer *leapmuxv1.QuestionAnswer) (any, bool, error) {
	values := make([]string, 0, len(answer.GetSelected())+1)
	for _, selected := range answer.GetSelected() {
		index, err := strconv.Atoi(selected)
		if err != nil || index < 0 || index >= len(q.nativeValues) {
			return nil, false, agent.InvalidControlDecision("question %d offers no option %q", n, selected)
		}
		// Two options can share one value, and omp reads each value once.
		if value := q.nativeValues[index]; !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	typed := agent.TrimJavaScriptSpace(answer.GetCustomText())
	if typed != "" && slices.Contains(q.nativeValues, typed) {
		return nil, false, agent.InvalidControlDecision("question %d: the typed answer %q is the value of an option, so choose that option", n, typed)
	}
	if q.array {
		if typed != "" {
			values = append(values, typed)
		}
		return values, true, nil
	}
	// A single choice takes one option or the typed text, never both.
	switch {
	case typed != "":
		return typed, true, nil
	case len(values) == 0:
		return nil, false, nil
	default:
		return values[0], true, nil
	}
}
