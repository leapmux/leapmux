package ohmypi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// A form that asks more than choices goes to the form of an elicitation,
// whole, as one JSON Schema. Each field and each card is one property, in the
// order of the form:
//
//   - A text field is a string, or a number for a `number` or a `range`
//     input. Its prefilled text is the default, and its limits stay. A
//     textarea is multiline, a password is a secret, and a placeholder
//     shows while the field is empty (field rules).
//   - A choice field is a choice among the options that the reader can
//     choose, each by its index, titled with its label. A checkbox field is a
//     list. Its checked options are the default. omp's free-text "Other"
//     answer is one more option, whose text a field below it asks.
//   - A card is a choice between its yes and its no label, which states true
//     or false, and states nothing when the reader skips it. Its pictures
//     show beside its question (a field rule).
//
// The message of the form is the instruction of the `ask` call, which omp
// shows above the form.
//
// The pattern of a text field is no part of its schema: omp ignores a pattern
// that is no valid expression, and the browser's validator refuses the whole
// form for one. omp checks no pattern of an RPC answer either.

// The keys of the properties: the n-th field, the "Other" text of the n-th
// field, and the n-th card. A key of LeapMux's own keeps each property apart
// from every other, whatever the controls are named, and keeps the order of
// the form, which a key that reads as an integer would change.
func askFieldKey(index int) string { return "field" + strconv.Itoa(index+1) }
func askOtherKey(index int) string { return askFieldKey(index) + "-other" }
func askCardKey(index int) string  { return "card" + strconv.Itoa(index+1) }

// askOtherValue is the value of the "Other" option of a choice. An option's
// own value is its index, so no option takes it.
const askOtherValue = "other"

// askOtherLabel is omp's label of the "Other" answer (`OTHER_LABEL`).
const askOtherLabel = "Other"

// askRequiredText is the pattern of a required text: one character that is no
// white space, as omp asks of a required field (`fieldError`).
const askRequiredText = `\S`

// askElicitationPrompt states the form as the form of an elicitation, with the
// instruction of its `ask` call as its message.
func askElicitationPrompt(form askForm, instruction string) *leapmuxv1.ElicitationPrompt {
	properties := &providerkit.OrderedObject{}
	required := []string{}
	var rules []*leapmuxv1.ElicitationFieldRule
	for index, field := range form.fields {
		key := askFieldKey(index)
		if text := field.text; text != nil {
			properties.Set(key, askTextSchema(*text).Encode())
			if text.Required {
				required = append(required, key)
			}
			if rule := askTextRule(key, *text); rule != nil {
				rules = append(rules, rule)
			}
			continue
		}
		choice := *field.choice
		properties.Set(key, askChoiceSchema(choice).Encode())
		if choice.Required {
			required = append(required, key)
		}
		if choice.AllowCustomText {
			other := &providerkit.OrderedObject{}
			other.Set("type", providerkit.JSONText("string"))
			other.Set("title", providerkit.JSONText(choice.Question+" ("+askOtherLabel+")"))
			other.Set("pattern", providerkit.JSONText(askRequiredText))
			properties.Set(askOtherKey(index), other.Encode())
			// The field is required only while the reader chooses "Other".
			required = append(required, askOtherKey(index))
			rules = append(rules, &leapmuxv1.ElicitationFieldRule{
				Key: askOtherKey(index),
				Conditions: []*leapmuxv1.ElicitationFieldCondition{{
					Field: key, Comparison: leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_EQUAL,
					ValueJson: string(providerkit.JSONText(askOtherValue)),
				}},
			})
		}
	}
	for index, card := range form.cards {
		properties.Set(askCardKey(index), askCardSchema(card).Encode())
		if len(card.Pictures) > 0 {
			rule := &leapmuxv1.ElicitationFieldRule{Key: askCardKey(index)}
			for _, picture := range card.Pictures {
				rule.Pictures = append(rule.Pictures, &leapmuxv1.ElicitationPicture{
					MimeType: picture.MIMEType, Data: picture.Data, Alt: picture.Alt,
					Width: uint32(picture.Width), Height: uint32(picture.Height), //nolint:gosec // readAskPicture caps each side at askPictureMaxSide.
				})
			}
			rules = append(rules, rule)
		}
	}
	schema := &providerkit.OrderedObject{}
	schema.Set("type", providerkit.JSONText("object"))
	schema.Set("properties", properties.Encode())
	schema.Set("required", providerkit.JSONText(required))
	return &leapmuxv1.ElicitationPrompt{
		Mode:       contracts.MCPElicitationModeForm,
		Message:    instruction,
		SchemaJson: string(schema.Encode()),
		FieldRules: rules,
	}
}

// askTitled is the schema of a property titled with question, whose
// description is context, as Markdown (askContext.markdown).
func askTitled(question, context string) *providerkit.OrderedObject {
	schema := &providerkit.OrderedObject{}
	schema.Set("title", providerkit.JSONText(question))
	if context != "" {
		schema.Set("description", providerkit.JSONText(context))
	}
	return schema
}

// askTextSchema is the schema of a text field.
func askTextSchema(field askTextField) *providerkit.OrderedObject {
	schema := askTitled(field.Question, field.Context.markdown())
	if field.numeric() {
		schema.Set("type", providerkit.JSONText("number"))
		if number, ok := askParseNumber(field.Value); ok {
			schema.Set("default", providerkit.JSONText(number))
		}
		setNumber(schema, "minimum", field.Min)
		setNumber(schema, "maximum", field.Max)
	} else {
		schema.Set("type", providerkit.JSONText("string"))
		if field.Value != "" {
			schema.Set("default", providerkit.JSONText(field.Value))
		}
		switch field.InputType {
		case "email":
			schema.Set("format", providerkit.JSONText("email"))
		case "url":
			schema.Set("format", providerkit.JSONText("uri"))
		}
		if field.Required {
			schema.Set("pattern", providerkit.JSONText(askRequiredText))
		}
	}
	setNumber(schema, "minLength", field.MinLength)
	setNumber(schema, "maxLength", field.MaxLength)
	return schema
}

// setNumber sets key to value, unless value is nil.
func setNumber(schema *providerkit.OrderedObject, key string, value *float64) {
	if value != nil {
		schema.Set(key, providerkit.JSONText(*value))
	}
}

// askTextRule is the rule of a text field, or nil for one that needs none.
func askTextRule(key string, field askTextField) *leapmuxv1.ElicitationFieldRule {
	rule := &leapmuxv1.ElicitationFieldRule{
		Key:         key,
		Multiline:   field.InputType == "textarea",
		Secret:      field.InputType == "password",
		Placeholder: field.Placeholder,
	}
	if !rule.GetMultiline() && !rule.GetSecret() && rule.GetPlaceholder() == "" {
		return nil
	}
	return rule
}

// askChoiceConst is one option of a choice: its value, titled with its label.
type askChoiceConst struct {
	Const string `json:"const"`
	Title string `json:"title"`
}

// askChoiceSchema is the schema of a choice field.
func askChoiceSchema(question askQuestion) *providerkit.OrderedObject {
	options := make([]askChoiceConst, 0, len(question.Options)+1)
	for _, option := range question.Options {
		options = append(options, askChoiceConst{Const: option.Value, Title: option.Label})
	}
	if question.AllowCustomText {
		options = append(options, askChoiceConst{Const: askOtherValue, Title: askOtherLabel})
	}
	schema := askTitled(question.Question, question.Context.markdown())
	initial := question.initialValues()
	if !question.Multi {
		schema.Set("type", providerkit.JSONText("string"))
		schema.Set("oneOf", providerkit.JSONText(options))
		if len(initial) > 0 {
			schema.Set("default", providerkit.JSONText(initial[0]))
		}
		return schema
	}
	items := &providerkit.OrderedObject{}
	items.Set("type", providerkit.JSONText("string"))
	items.Set("anyOf", providerkit.JSONText(options))
	schema.Set("type", providerkit.JSONText("array"))
	schema.Set("items", items.Encode())
	schema.Set("uniqueItems", providerkit.JSONText(true))
	if question.Required {
		schema.Set("minItems", providerkit.JSONText(1))
	}
	if len(initial) > 0 {
		schema.Set("default", providerkit.JSONText(initial))
	}
	return schema
}

// askCardConst is one answer of a card: true or false, titled with its label.
type askCardConst struct {
	Const bool   `json:"const"`
	Title string `json:"title"`
}

// askCardSchema is the schema of a card.
func askCardSchema(card askCard) *providerkit.OrderedObject {
	schema := askTitled(card.Question, card.Context.markdown())
	schema.Set("type", providerkit.JSONText("boolean"))
	schema.Set("oneOf", providerkit.JSONText([]askCardConst{{Const: true, Title: card.Yes}, {Const: false, Title: card.No}}))
	return schema
}

// elicitationFormAnswer answers a form that went to the form of an
// elicitation: an accept sends the form's data, which askElicitationData
// builds from the content, and a refusal or a cancellation cancels the form.
func elicitationFormAnswer(input agent.ControlAnswerInput, request askFormRequest) (agent.ControlAnswer, error) {
	decision, err := agent.ElicitationDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetAction() != leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT {
		return cancelResponse(input.RequestID)
	}
	// ReadControlRequest read the prompt from the same form, so this succeeds.
	form, err := readAskForm(request)
	if err != nil {
		return agent.ControlAnswer{}, fmt.Errorf("read the Oh My Pi form: %w", err)
	}
	content := map[string]json.RawMessage{}
	if raw := decision.GetContentJson(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &content); err != nil {
			return agent.ControlAnswer{}, agent.InvalidControlDecision("the form content is not a JSON object")
		}
	}
	data, err := askElicitationData(form, content)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	return dialogResponse(input.RequestID, contracts.OhMyPiDialogResponseData, data)
}

// askElicitationData builds the form data from the content of the form: one
// entry for each field and each card that the content answers. It refuses a
// property that the form does not state, and a value of another type than
// its schema states.
func askElicitationData(form askForm, content map[string]json.RawMessage) (map[string]any, error) {
	known := make(map[string]struct{}, len(content))
	data := make(map[string]any, len(content))
	for index, field := range form.fields {
		key := askFieldKey(index)
		known[key] = struct{}{}
		raw, answered := content[key]
		if text := field.text; text != nil {
			if !answered {
				continue
			}
			value, err := askTextValue(*text, key, raw)
			if err != nil {
				return nil, err
			}
			data[text.ID] = value
			continue
		}
		choice := *field.choice
		answer, err := askChoiceAnswer(choice, key, raw, answered)
		if err != nil {
			return nil, err
		}
		if choice.AllowCustomText {
			otherKey := askOtherKey(index)
			known[otherKey] = struct{}{}
			if otherRaw, typed := content[otherKey]; typed {
				// The form asks the text only while the choice is "Other".
				if !answer.other {
					return nil, agent.InvalidControlDecision("%s states the text of %q, but %s does not choose it", otherKey, askOtherLabel, key)
				}
				if err := askDecode(otherRaw, &answer.CustomText); err != nil {
					return nil, agent.InvalidControlDecision("%s takes text", otherKey)
				}
			}
		}
		if !answered {
			continue
		}
		value, present, err := choice.formValue(index+1, answer.QuestionAnswer)
		if err != nil {
			return nil, err
		}
		if present {
			data[choice.ID] = value
		}
	}
	for index, card := range form.cards {
		key := askCardKey(index)
		known[key] = struct{}{}
		raw, answered := content[key]
		if !answered {
			continue
		}
		var verdict bool
		if err := askDecode(raw, &verdict); err != nil {
			return nil, agent.InvalidControlDecision("%s takes true or false", key)
		}
		data[card.ID] = verdict
	}
	for key := range content {
		if _, ok := known[key]; !ok {
			return nil, agent.InvalidControlDecision("the form has no field %q", key)
		}
	}
	return data, nil
}

// askTextValue reads the answer of a text field: text, or a number for a
// numeric field, which also takes the text of one.
func askTextValue(field askTextField, key string, raw json.RawMessage) (any, error) {
	var text string
	if err := askDecode(raw, &text); err == nil {
		return text, nil
	}
	if field.numeric() {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var number json.Number
		if err := decoder.Decode(&number); err == nil {
			if value, err := number.Float64(); err == nil && !math.IsInf(value, 0) {
				return number, nil
			}
		}
		return nil, agent.InvalidControlDecision("%s takes a number", key)
	}
	return nil, agent.InvalidControlDecision("%s takes text", key)
}

// askChoiceDecision is the answer of a choice field, and whether it chooses
// "Other".
type askChoiceDecision struct {
	*leapmuxv1.QuestionAnswer
	other bool
}

// askChoiceAnswer reads the content of a choice field as the answer to its
// question: one option, or a list of them for a field of several. Each value
// must be an option that the reader can choose, or "Other" for a field that
// offers it.
func askChoiceAnswer(question askQuestion, key string, raw json.RawMessage, answered bool) (askChoiceDecision, error) {
	decision := askChoiceDecision{QuestionAnswer: &leapmuxv1.QuestionAnswer{}}
	if !answered {
		return decision, nil
	}
	var values []string
	if question.Multi {
		if err := askDecode(raw, &values); err != nil {
			return decision, agent.InvalidControlDecision("%s takes a list of options", key)
		}
	} else {
		var value string
		if err := askDecode(raw, &value); err != nil {
			return decision, agent.InvalidControlDecision("%s takes one option", key)
		}
		values = []string{value}
	}
	for _, value := range values {
		switch {
		case value == askOtherValue && question.AllowCustomText:
			decision.other = true
		case question.offers(value):
			decision.Selected = append(decision.Selected, value)
		default:
			return decision, agent.InvalidControlDecision("%s offers no option %q", key, value)
		}
	}
	return decision, nil
}

// askDecode decodes the JSON value raw into target, and refuses null, which
// JSON decoding would read as the zero value of target.
func askDecode(raw json.RawMessage, target any) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("the value is null")
	}
	return json.Unmarshal(raw, target)
}
