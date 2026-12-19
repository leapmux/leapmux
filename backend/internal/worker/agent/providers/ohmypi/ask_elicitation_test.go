package ohmypi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// ompMixedForm is the HTML of an `ask` form that asks more than choices: a
// required text field with a placeholder, a prefilled textarea, a number, an
// email, a password, a radio group with omp's "Other" answer, a required
// checkbox group, a lone checkbox and a <select>.
const ompMixedForm = `<form>` +
	`<p>Configure the release.</p>` +
	`<label>Project <input name=project value=leapmux placeholder="A short name" required minlength=2 maxlength=40></label>` +
	`<label>Notes <textarea name=notes>` + "\n" + `First line` + "\n" + `Second line</textarea></label>` +
	`<label>Replicas <input type=number name=replicas value=3 min=1 max=9></label>` +
	`<label>Contact <input type=email name=contact></label>` +
	`<label>Token <input type=password name=token></label>` +
	`<fieldset><legend>Region</legend><label><input type=radio name=region value=us checked>US</label><label><input type=radio name=region value=eu>EU</label></fieldset>` +
	`<fieldset><legend>Targets</legend><label><input type=checkbox name=targets value=web checked required>Web</label><label><input type=checkbox name=targets value=cli>CLI</label><label><input type=checkbox name=targets value=old checked disabled>Old</label></fieldset>` +
	`<label><input type=checkbox name=notify value=yes>Notify the team</label>` +
	`<label>Channel<select name=channel><option value=stable>Stable</option><option value=beta selected>Beta</option></select></label>` +
	`</form>`

// ompDeckForm is the HTML of an `ask` form of a swipe deck. omp asks a deck
// only in a form that holds no named field beside its cards, and only when
// each card has a name of its own (`deckProblems`, omp 19.6.0).
const ompDeckForm = `<form><p>Review the releases</p>` +
	`<booldeck yes="Ship it" no=Hold><card name=web><h3>Ship the web app?</h3><p>Tests pass.</p></card>` +
	`<card name=cli no="Not yet"><p>Ship the CLI?</p></card></booldeck></form>`

// The form goes to the elicitation whole: each field is one property, in the
// order of the form, with its prefilled value, its limits and its options.
func TestAskElicitationPromptStatesTheWholeForm(t *testing.T) {
	t.Parallel()
	got := readOmpPrompt(t, ompForm(ompMixedForm), nil)
	elicitation := got.GetElicitation()
	require.NotNil(t, elicitation, protojson.Format(got))
	assert.Equal(t, contracts.MCPElicitationModeForm, elicitation.GetMode())
	assert.Equal(t, leapmuxv1.ElicitationPurpose_ELICITATION_PURPOSE_UNSPECIFIED, elicitation.GetPurpose())
	assert.JSONEq(t, `{
		"type": "object",
		"properties": {
			"field1": {"title": "Project", "description": "Configure the release.", "type": "string", "default": "leapmux", "pattern": "\\S", "minLength": 2, "maxLength": 40},
			"field2": {"title": "Notes", "type": "string", "default": "First line\nSecond line"},
			"field3": {"title": "Replicas", "type": "number", "default": 3, "minimum": 1, "maximum": 9},
			"field4": {"title": "Contact", "type": "string", "format": "email"},
			"field5": {"title": "Token", "type": "string"},
			"field6": {"title": "Region", "type": "string", "oneOf": [{"const": "0", "title": "US"}, {"const": "1", "title": "EU"}, {"const": "other", "title": "Other"}], "default": "0"},
			"field6-other": {"type": "string", "title": "Region (Other)", "pattern": "\\S"},
			"field7": {"title": "Targets", "type": "array", "items": {"type": "string", "anyOf": [{"const": "0", "title": "Web"}, {"const": "1", "title": "CLI"}, {"const": "other", "title": "Other"}]}, "uniqueItems": true, "minItems": 1, "default": ["0"]},
			"field7-other": {"type": "string", "title": "Targets (Other)", "pattern": "\\S"},
			"field8": {"title": "Notify the team", "type": "array", "items": {"type": "string", "anyOf": [{"const": "0", "title": "Notify the team"}]}, "uniqueItems": true},
			"field9": {"title": "Channel", "type": "string", "oneOf": [{"const": "0", "title": "Stable"}, {"const": "1", "title": "Beta"}], "default": "1"}
		},
		"required": ["field1", "field6-other", "field7", "field7-other"]
	}`, elicitation.GetSchemaJson())
	var order struct {
		Properties json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(elicitation.GetSchemaJson()), &order))
	keys := orderedKeys(t, order.Properties)
	assert.Equal(t, []string{"field1", "field2", "field3", "field4", "field5", "field6", "field6-other", "field7", "field7-other", "field8", "field9"}, keys, "the properties keep the order of the form")

	equal := leapmuxv1.ElicitationFieldComparison_ELICITATION_FIELD_COMPARISON_EQUAL
	want := []*leapmuxv1.ElicitationFieldRule{
		{Key: "field1", Placeholder: "A short name"},
		{Key: "field2", Multiline: true},
		{Key: "field5", Secret: true},
		{Key: "field6-other", Conditions: []*leapmuxv1.ElicitationFieldCondition{{Field: "field6", Comparison: equal, ValueJson: `"other"`}}},
		{Key: "field7-other", Conditions: []*leapmuxv1.ElicitationFieldCondition{{Field: "field7", Comparison: equal, ValueJson: `"other"`}}},
	}
	require.Len(t, elicitation.GetFieldRules(), len(want))
	for index, rule := range want {
		assert.Equal(t, protojson.Format(rule), protojson.Format(elicitation.GetFieldRules()[index]))
	}
}

// orderedKeys lists the keys of a JSON object in their order.
func orderedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	require.NoError(t, err)
	require.Equal(t, json.Delim('{'), token)
	var keys []string
	for decoder.More() {
		token, err := decoder.Token()
		require.NoError(t, err)
		keys = append(keys, token.(string))
		var value json.RawMessage
		require.NoError(t, decoder.Decode(&value))
	}
	return keys
}

// A text field states no default for an empty value, and a number field
// none for a value that is no number. A field whose value is blank keeps no
// placeholder rule for an empty placeholder.
func TestAskElicitationTextSchemaEdges(t *testing.T) {
	t.Parallel()
	form, err := readAskForm(askFormRequest{markup: `<form><label>Count <input type=number name=count value=" 7 "></label><label>Size <input type=range name=size value=wide></label><label>Site <input type=url name=site></label><label>Notes <textarea name=notes required></textarea></label></form>`})
	require.NoError(t, err)
	prompt := askElicitationPrompt(form, "")
	assert.JSONEq(t, `{
		"type": "object",
		"properties": {
			"field1": {"title": "Count", "type": "number", "default": 7},
			"field2": {"title": "Size", "type": "number"},
			"field3": {"title": "Site", "type": "string", "format": "uri"},
			"field4": {"title": "Notes", "type": "string", "pattern": "\\S"}
		},
		"required": ["field4"]
	}`, prompt.GetSchemaJson())
	require.Len(t, prompt.GetFieldRules(), 1)
	assert.Equal(t, "field4", prompt.GetFieldRules()[0].GetKey())
	assert.True(t, prompt.GetFieldRules()[0].GetMultiline())
}

// The content of the form becomes omp's form data: text and numbers as they
// are, an option by its native value, and omp's "Other" answer as its typed
// text. A property that the content leaves out sends nothing.
func TestAskElicitationDataBuildsTheFormData(t *testing.T) {
	t.Parallel()
	form, err := readAskForm(askFormRequest{markup: ompMixedForm})
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		content string
		want    string
	}{
		"every field and the card": {
			`{"field1":"leapmux-e2e","field2":"First line\nSecond line","field3":5,"field4":"dev@leapmux.dev","field5":"s3cret","field6":"1","field7":["1","0"],"field8":["0"],"field9":"0"}`,
			`{"project":"leapmux-e2e","notes":"First line\nSecond line","replicas":5,"contact":"dev@leapmux.dev","token":"s3cret","region":"eu","targets":["cli","web"],"notify":"yes","channel":"stable"}`,
		},
		"the Other answers": {
			`{"field1":"x","field6":"other","field6-other":" APAC ","field7":["0","other"],"field7-other":"Docs"}`,
			`{"project":"x","region":"APAC","targets":["web","Docs"]}`,
		},
		"a blank Other answer is none": {
			`{"field6":"other","field6-other":"  ","field7":["other"],"field7-other":""}`,
			`{"targets":[]}`,
		},
		"a number as text and a lone checkbox left empty": {
			`{"field3":"12","field8":[],"field2":""}`,
			`{"replicas":"12","notes":""}`,
		},
		"nothing": {
			`{}`,
			`{}`,
		},
	} {
		var content map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(tc.content), &content), name)
		data, err := askElicitationData(form, content)
		require.NoError(t, err, name)
		encoded, err := json.Marshal(data)
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(encoded), name)
	}
}

// Content that the form cannot hold fails before anything reaches omp, so
// the request stays open for another answer.
func TestAskElicitationDataRefusesContentThatTheFormCannotHold(t *testing.T) {
	t.Parallel()
	form, err := readAskForm(askFormRequest{markup: ompMixedForm})
	require.NoError(t, err)
	for name, content := range map[string]string{
		"an unknown property":                  `{"field99":"x"}`,
		"the native name of a field":           `{"project":"x"}`,
		"a number for text":                    `{"field1":5}`,
		"text for a number":                    `{"field3":true}`,
		"a list for a single choice":           `{"field6":["0"]}`,
		"one option for a list":                `{"field7":"0"}`,
		"an option that the field lacks":       `{"field6":"7"}`,
		"the disabled option":                  `{"field7":["2"]}`,
		"an option by its native value":        `{"field9":"beta"}`,
		"Other for a field without it":         `{"field9":"other"}`,
		"the text of Other without its choice": `{"field6":"0","field6-other":"APAC"}`,
		"the text of Other alone":              `{"field6-other":"APAC"}`,
		"typed text that is an option's value": `{"field6":"other","field6-other":"eu"}`,
		"a number that no float holds":         `{"field3":1e999}`,
		"null for text":                        `{"field1":null}`,
		"null for a choice":                    `{"field6":null}`,
		"null for a list":                      `{"field7":null}`,
		"null for the text of Other":           `{"field6":"other","field6-other":null}`,
	} {
		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(content), &raw), name)
		_, err := askElicitationData(form, raw)
		require.Error(t, err, name)
		assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
	}
}

// An accept answers the dialog with the form's data, and a refusal or a
// cancellation cancels the form.
func TestAnswerControlRequest_AnElicitationOfAFormTakesItsData(t *testing.T) {
	t.Parallel()
	accepted, err := answerOmp(t, ompForm(ompMixedForm), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"field1":"leapmux","field6":"other","field6-other":"APAC"}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","data":{"project":"leapmux","region":"APAC"}}`, string(accepted.Content))
	for _, action := range []leapmuxv1.ElicitationAction{leapmuxv1.ElicitationAction_ELICITATION_ACTION_DECLINE, leapmuxv1.ElicitationAction_ELICITATION_ACTION_CANCEL} {
		answer, err := answerOmp(t, ompForm(ompMixedForm), agenttest.ElicitationDecision(action, ""))
		require.NoError(t, err, action)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","cancelled":true}`, string(answer.Content), action)
	}
	_, err = answerOmp(t, ompForm(ompMixedForm), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"field1":5}`))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision)
	_, err = answerOmp(t, ompDialog("confirm", map[string]any{"title": "Proceed?"}), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{}`))
	assert.Error(t, err, "an elicitation answers a form alone")
}

// A swipe deck goes to the elicitation as one choice for each card between
// its yes and its no label. A card states true or false, and nothing when
// the reader skips it.
func TestAskElicitationOfASwipeDeck(t *testing.T) {
	t.Parallel()
	got := readOmpPrompt(t, ompForm(ompDeckForm), nil)
	elicitation := got.GetElicitation()
	require.NotNil(t, elicitation, protojson.Format(got))
	assert.JSONEq(t, `{
		"type": "object",
		"properties": {
			"card1": {"title": "Ship the web app?", "description": "Tests pass.", "type": "boolean", "oneOf": [{"const": true, "title": "Ship it"}, {"const": false, "title": "Hold"}]},
			"card2": {"title": "Ship the CLI?", "type": "boolean", "oneOf": [{"const": true, "title": "Ship it"}, {"const": false, "title": "Not yet"}]}
		},
		"required": []
	}`, elicitation.GetSchemaJson())
	assert.Empty(t, elicitation.GetFieldRules())

	answer, err := answerOmp(t, ompForm(ompDeckForm), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"card2":false}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","data":{"cli":false}}`, string(answer.Content), "a skipped card sends nothing")
	answer, err = answerOmp(t, ompForm(ompDeckForm), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"card1":true,"card2":true}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","data":{"web":true,"cli":true}}`, string(answer.Content))
	for name, content := range map[string]string{
		"text for a card":     `{"card1":"true"}`,
		"a card that is none": `{"card3":true}`,
		"a card by its name":  `{"web":true}`,
		"null for a card":     `{"card1":null}`,
	} {
		_, err := answerOmp(t, ompForm(ompDeckForm), agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, content))
		assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
	}
}

// A card shows each picture that the form carries beside its question, and a
// card with no text asks the alternative text of its first picture. The
// pictures of a card do not reach its context.
func TestAskElicitationShowsThePicturesOfACard(t *testing.T) {
	t.Parallel()
	logo := testPNG(t, 3, 2)
	markup := `<form><booldeck>` +
		`<card name=logo><img src="` + dataURL("image/png", logo) + `" alt="The new logo"><p>Keep it?</p></card>` +
		`<card name=banner><img src="` + dataURL("image/png", logo) + `" alt="The banner"></card>` +
		`</booldeck></form>`
	got := readOmpPrompt(t, ompForm(markup), nil)
	elicitation := got.GetElicitation()
	require.NotNil(t, elicitation, protojson.Format(got))
	assert.JSONEq(t, `{
		"type": "object",
		"properties": {
			"card1": {"title": "Keep it?", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]},
			"card2": {"title": "The banner", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]}
		},
		"required": []
	}`, elicitation.GetSchemaJson())
	want := []*leapmuxv1.ElicitationFieldRule{
		{Key: "card1", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/png", Data: logo, Alt: "The new logo", Width: 3, Height: 2}}},
		{Key: "card2", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/png", Data: logo, Alt: "The banner", Width: 3, Height: 2}}},
	}
	require.Len(t, elicitation.GetFieldRules(), len(want))
	for index, rule := range want {
		assert.Equal(t, protojson.Format(rule), protojson.Format(elicitation.GetFieldRules()[index]))
	}
}

// The SVG picture of a card, inline or in a data URL, goes to the form as an
// SVG document, which the browser draws in an <img>. An inline svg becomes a
// document of its own: the markup of the form, with the SVG namespace that a
// document needs and HTML leaves out. Its alternative text is its aria-label,
// else the text of its <title> on one line (`svgTitle`, omp 19.6.0), and a
// card with no text asks it.
func TestAskElicitationShowsTheSVGPictureOfACard(t *testing.T) {
	t.Parallel()
	markup := `<form><booldeck>` +
		`<card name=inline><p>Keep the chart?</p><svg viewBox="0 0 2 1" aria-label=" Chart "><title>Ignored</title><rect width="1" height="1" fill="#123456"/><text x="1" y="1">a &amp; b&nbsp;c</text></svg></card>` +
		`<card name=linked><p>Keep the link?</p><svg viewBox="0 0 1 1"><use xlink:href="#dot"/></svg></card>` +
		`<card name=url><img src="` + dataURL("image/svg+xml", []byte(testSVG)) + `" alt="A circle"></card>` +
		`<card name=titled><svg viewBox="0 0 1 1" aria-label=""><title> A` + "\n" + ` dot </title><circle r="1"/></svg></card>` +
		`</booldeck></form>`
	got := readOmpPrompt(t, ompForm(markup), nil)
	elicitation := got.GetElicitation()
	require.NotNil(t, elicitation, protojson.Format(got))
	want := []*leapmuxv1.ElicitationFieldRule{
		{Key: "card1", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/svg+xml", Alt: "Chart", Data: []byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 2 1" aria-label=" Chart "><title>Ignored</title><rect width="1" height="1" fill="#123456"></rect><text x="1" y="1">a &amp; b` + "\u00a0" + `c</text></svg>`)}}},
		{Key: "card2", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/svg+xml", Data: []byte(
			`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 1 1"><use xlink:href="#dot"></use></svg>`)}}},
		{Key: "card3", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/svg+xml", Data: []byte(testSVG), Alt: "A circle"}}},
		{Key: "card4", Pictures: []*leapmuxv1.ElicitationPicture{{MimeType: "image/svg+xml", Alt: "A dot", Data: []byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" aria-label=""><title> A` + "\n" + ` dot </title><circle r="1"></circle></svg>`)}}},
	}
	require.Len(t, elicitation.GetFieldRules(), len(want))
	for index, rule := range want {
		assert.Equal(t, protojson.Format(rule), protojson.Format(elicitation.GetFieldRules()[index]))
	}
	assert.JSONEq(t, `{
		"type": "object",
		"properties": {
			"card1": {"title": "Keep the chart?", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]},
			"card2": {"title": "Keep the link?", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]},
			"card3": {"title": "A circle", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]},
			"card4": {"title": "A dot", "type": "boolean", "oneOf": [{"const": true, "title": "Yes"}, {"const": false, "title": "No"}]}
		},
		"required": []
	}`, elicitation.GetSchemaJson())
}

// askCardText is the question and the context of each card of a form, by
// the key of its field.
func askCardText(t *testing.T, elicitation *leapmuxv1.ElicitationPrompt) map[string][2]string {
	t.Helper()
	var schema struct {
		Properties map[string]struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(elicitation.GetSchemaJson()), &schema))
	cards := make(map[string][2]string, len(schema.Properties))
	for key, property := range schema.Properties {
		cards[key] = [2]string{property.Title, property.Description}
	}
	return cards
}

// The Worker loads a card's picture at an address, as omp does, and the
// request carries it as a data URL under the address that the form states.
// The reader reads that data URL as any other. A loaded entry that is no data
// URL, an entry that states why the picture did not load, and an address that
// no entry states show the card with a note in place of its picture.
func TestAskElicitationShowsALoadedPictureOfACard(t *testing.T) {
	t.Parallel()
	logo := testPNG(t, 3, 2)
	markup := `<form><booldeck><card name=logo><p>Keep it?</p><img src="shots/logo.png" alt="Logo"></card></booldeck></form>`
	payload := ompForm(markup)
	payload[askLoadedPicturesField] = map[string]any{"shots/logo.png": map[string]string{"url": dataURL("image/png", logo)}}
	elicitation := readOmpPrompt(t, payload, nil).GetElicitation()
	require.NotNil(t, elicitation)
	require.Len(t, elicitation.GetFieldRules(), 1)
	assert.Equal(t, protojson.Format(&leapmuxv1.ElicitationFieldRule{Key: "card1", Pictures: []*leapmuxv1.ElicitationPicture{
		{MimeType: "image/png", Data: logo, Alt: "Logo", Width: 3, Height: 2},
	}}), protojson.Format(elicitation.GetFieldRules()[0]))
	answer, err := answerOmp(t, payload, agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"card1":true}`))
	require.NoError(t, err, "the answer reads the same form")
	assert.Contains(t, string(answer.Content), `"logo":true`)

	for name, tc := range map[string]struct {
		loaded any
		reason string
	}{
		"an entry that is no data URL": {map[string]any{"shots/logo.png": map[string]string{"url": "https://example.com/logo.png"}}, "the picture is no data URL"},
		"an entry of a reason":         {map[string]any{"shots/logo.png": map[string]string{"error": "the server answered 404 Not Found"}}, "the server answered 404 Not Found"},
		"a reason with a period":       {map[string]any{"shots/logo.png": map[string]string{"error": "The system cannot find the file specified."}}, "The system cannot find the file specified"},
		"an entry of another address":  {map[string]any{"shots/other.png": map[string]string{"url": dataURL("image/png", logo)}}, "the picture did not load"},
		"no entries":                   {map[string]any{}, "the picture did not load"},
		"entries that are no object":   {[]string{dataURL("image/png", logo)}, "the picture did not load"},
	} {
		payload := ompForm(markup)
		payload[askLoadedPicturesField] = tc.loaded
		elicitation := readOmpPrompt(t, payload, nil).GetElicitation()
		require.NotNil(t, elicitation, name)
		assert.Empty(t, elicitation.GetFieldRules(), name)
		assert.Equal(t, map[string][2]string{"card1": {"Keep it?", `\[LeapMux cannot show the picture "Logo": ` + tc.reason + `.\]`}}, askCardText(t, elicitation), name)
	}
}

// The control request carries its payload and the prompt that the reader
// builds in one message, so the payload counts against the message limit of
// the prompt.
func TestAskFormCountsItsRequestAgainstTheMessageLimit(t *testing.T) {
	t.Parallel()
	markup := `<form><label>The name of the project <input name=name></label></form>`
	require.NotNil(t, readOmpPrompt(t, ompForm(markup), nil).GetElicitation())
	payload := ompForm(markup)
	payload["padding"] = strings.Repeat("x", contracts.MaxMessageSize-len(ompJSON(t, ompForm(markup)))-30)
	assert.Equal(t, leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNRECOGNIZED, readOmpPrompt(t, payload, nil).GetUnreadable())
}

// A card whose picture the form cannot draw shows a note in place of the
// picture that states why, as omp's own form shows a picture that does not
// load. The other pictures of the card still show, and a card with no text
// asks the alternative text of its first picture, drawn or not.
func TestAskElicitationNotesACardPictureThatTheFormCannotDraw(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		picture, reason string
	}{
		"a remote picture":   {`<img src="https://example.com/logo.png" alt="Logo">`, "the picture did not load"},
		"a broken SVG":       {`<img src="` + dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg">`)) + `" alt="Logo">`, "the SVG picture is no well-formed XML: XML syntax error on line 1: unexpected EOF"},
		"a mislabeled type":  {`<img src="` + dataURL("image/gif", testPNG(t, 1, 1)) + `" alt="Logo">`, `the picture states the type "image/gif", but its bytes are "image/png"`},
		"an SVG of no bytes": {`<img src="data:image/svg+xml," alt="Logo">`, "the picture holds no bytes"},
	} {
		markup := `<form><booldeck><card name=logo><p>Keep it?</p>` + tc.picture + `<p>Tests pass.</p></card></booldeck></form>`
		elicitation := readOmpPrompt(t, ompForm(markup), nil).GetElicitation()
		require.NotNil(t, elicitation, name)
		assert.Empty(t, elicitation.GetFieldRules(), name)
		assert.Equal(t, map[string][2]string{"card1": {"Keep it?", `\[LeapMux cannot show the picture "Logo": ` + tc.reason + `.\]` + "\n\nTests pass."}}, askCardText(t, elicitation), name)
	}

	logo := testPNG(t, 1, 1)
	markup := `<form><booldeck><card name=logo>` +
		`<img src="https://example.com/logo.png" alt=" The old  logo ">` +
		`<img src="` + dataURL("image/png", logo) + `" alt="The new logo">` +
		`<img src="https://example.com/badge.png">` +
		`</card></booldeck></form>`
	elicitation := readOmpPrompt(t, ompForm(markup), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Equal(t, map[string][2]string{"card1": {"The old logo", `\[LeapMux cannot show the picture "The old logo": the picture did not load.\]` +
		"\n\n" + `\[LeapMux cannot show a picture here: the picture did not load.\]`}}, askCardText(t, elicitation))
	require.Len(t, elicitation.GetFieldRules(), 1)
	assert.Equal(t, protojson.Format(&leapmuxv1.ElicitationFieldRule{Key: "card1", Pictures: []*leapmuxv1.ElicitationPicture{
		{MimeType: "image/png", Data: logo, Alt: "The new logo", Width: 1, Height: 1},
	}}), protojson.Format(elicitation.GetFieldRules()[0]))
}

// The pictures of one form hold at most askPictureMaxPixels together, as one
// picture of the largest size does: a browser decodes each picture whole, so
// many small files of many pixels would exhaust the reader's memory. A picture
// beyond the limit shows as a note that states why.
func TestAskElicitationLimitsThePixelsOfAllPicturesTogether(t *testing.T) {
	t.Parallel()
	half := dataURL("image/png", testPNG(t, askPictureMaxSide, askPictureMaxSide/2))
	deck := func(cards ...string) string {
		markup := `<form><booldeck>`
		for index, picture := range cards {
			markup += fmt.Sprintf(`<card name=card%d><p>Keep it?</p><img src="%s"></card>`, index, picture)
		}
		return markup + `</booldeck></form>`
	}
	tooMany := fmt.Sprintf(`\[LeapMux cannot show a picture here: the pictures of the form exceed %d pixels together.\]`, askPictureMaxPixels)
	elicitation := readOmpPrompt(t, ompForm(deck(half, half)), nil).GetElicitation()
	require.NotNil(t, elicitation, "two pictures of half the pixels each fit")
	assert.Len(t, elicitation.GetFieldRules(), 2)

	elicitation = readOmpPrompt(t, ompForm(deck(half, half, dataURL("image/png", testPNG(t, 1, 1)))), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Len(t, elicitation.GetFieldRules(), 2, "one pixel more does not fit")
	assert.Equal(t, [2]string{"Keep it?", tooMany}, askCardText(t, elicitation)["card3"])

	// A browser draws an SVG at the size of its box, so an SVG counts as the
	// pixels of that box.
	almost := dataURL("image/png", testPNG(t, askPictureMaxSide, askPictureMaxSide-askPictureSVGPixels/askPictureMaxSide))
	svg := dataURL("image/svg+xml", []byte(testSVG))
	elicitation = readOmpPrompt(t, ompForm(deck(almost, svg)), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Len(t, elicitation.GetFieldRules(), 2, "an SVG fits the pixels that remain")
	elicitation = readOmpPrompt(t, ompForm(deck(almost, svg, svg)), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Len(t, elicitation.GetFieldRules(), 2, "a second SVG does not fit")
	assert.Equal(t, [2]string{"Keep it?", tooMany}, askCardText(t, elicitation)["card3"])
}

// The bytes of a picture count against the message limit of the request. A
// picture beyond the limit shows as a note that states why, and the rest of
// the form still shows. A picture of a data URL in the form takes more of the
// request than its bytes, so only a picture that the Worker loaded can reach
// the limit alone.
func TestAskElicitationNotesAPictureBeyondTheMessageLimit(t *testing.T) {
	t.Parallel()
	large := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><!--` + strings.Repeat("x", 20_000) + `--></svg>`)
	markup := `<form><booldeck><card name=chart><p>Keep the chart?</p><img src="chart.svg" alt="The chart"></card></booldeck></form>`
	form := func() map[string]any {
		payload := ompForm(markup)
		payload[askLoadedPicturesField] = map[string]any{"chart.svg": map[string]string{"url": dataURL("image/svg+xml", large)}}
		return payload
	}
	require.Len(t, readOmpPrompt(t, form(), nil).GetElicitation().GetFieldRules(), 1)
	payload := form()
	payload["padding"] = strings.Repeat("x", contracts.MaxMessageSize-len(ompJSON(t, form()))-10_000)
	elicitation := readOmpPrompt(t, payload, nil).GetElicitation()
	require.NotNil(t, elicitation, "the form shows without the picture")
	assert.Empty(t, elicitation.GetFieldRules())
	assert.Equal(t, [2]string{"Keep the chart?", `\[LeapMux cannot show the picture "The chart": the pictures of the form exceed the Worker message limit.\]`},
		askCardText(t, elicitation)["card1"])
}

// A picture of the form outside a card shows in neither the questions nor the
// form, so the context of the field that it belongs to states that it is
// there.
func TestAskFormNotesAPictureOutsideACard(t *testing.T) {
	t.Parallel()
	picture := `<img src="` + dataURL("image/png", testPNG(t, 1, 1)) + `" alt="Two logos">`
	questions := readOmpQuestions(t, ompForm(`<form><p>Compare the logos.</p>`+picture+`<fieldset><legend>Logo</legend><label><input type=radio name=logo value=a>A</label><label><input type=radio name=logo value=b>B</label></fieldset></form>`))
	require.Len(t, questions, 1)
	assert.Equal(t, "Compare the logos.\n\n"+`\[The form shows a picture here that LeapMux does not show.\]`, questions[0].GetContext())

	elicitation := readOmpPrompt(t, ompForm(`<form><label>Name <input name=name></label><svg viewBox="0 0 1 1"><rect width="1" height="1"/></svg></form>`), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.JSONEq(t, `{"type":"object","properties":{"field1":{"title":"Name","description":"\\[The form shows a picture here that LeapMux does not show.\\]","type":"string"}},"required":[]}`, elicitation.GetSchemaJson())
}

// A form of choice fields states the instruction of its `ask` call as the
// message of its questions. A select, which no `ask` call asks, states none.
func TestAskQuestionsStateTheInstructionOfTheAskCall(t *testing.T) {
	t.Parallel()
	markup := `<form><fieldset><legend>Color</legend><label><input type=radio name=color value=r>Red</label><label><input type=radio name=color value=b>Blue</label></fieldset></form>`
	question := readOmpPrompt(t, ompForm(markup), ompStartFrame("ask", map[string]any{"i": " Pick a color.\n", "html": markup})).GetQuestion()
	require.NotNil(t, question)
	assert.Equal(t, "Pick a color.", question.GetMessage())
	question = readOmpPrompt(t, ompForm(markup), nil).GetQuestion()
	require.NotNil(t, question)
	assert.Empty(t, question.GetMessage(), "no source states no message")
	sel := readOmpPrompt(t, map[string]any{"type": "extension_ui_request", "id": "s1", "method": "select", "title": "Which?", "options": []string{"A", "B"}}, nil).GetQuestion()
	require.NotNil(t, sel)
	assert.Empty(t, sel.GetMessage())
}

// The message of the form is the instruction of the `ask` call that asks it,
// from the call's start frame. A frame of another call, or of a call that
// asks another form, states none.
func TestAskElicitationStatesTheInstructionOfTheAskCall(t *testing.T) {
	t.Parallel()
	markup := `<form><label>Name <input name=name></label></form>`
	for name, tc := range map[string]struct {
		source map[string]any
		want   string
	}{
		"the ask call":                  {ompStartFrame("ask", map[string]any{"i": "  Name the project.\n", "html": markup}), "Name the project."},
		"an ask call of no instruction": {ompStartFrame("ask", map[string]any{"html": markup}), ""},
		"an ask call of another form":   {ompStartFrame("ask", map[string]any{"i": "Other", "html": "<form></form>"}), ""},
		"another tool":                  {ompStartFrame("bash", map[string]any{"i": "Other", "html": markup}), ""},
		"no source":                     {nil, ""},
	} {
		elicitation := readOmpPrompt(t, ompForm(markup), tc.source).GetElicitation()
		require.NotNil(t, elicitation, name)
		assert.Equal(t, tc.want, elicitation.GetMessage(), name)
	}
}

// A Mermaid diagram of a form, `<pre class="mermaid">` or `<pre><code
// class="language-mermaid">`, reaches the form of an elicitation as a mermaid
// code block in the description, which the form draws as a diagram with the
// chat's Mermaid renderer, as omp's own form draws it. A card asks its text,
// never its diagram.
func TestAskElicitationDrawsTheMermaidDiagramsOfAForm(t *testing.T) {
	t.Parallel()
	deck := `<form><p>Which findings should I fix?</p><booldeck yes="Fix" no="Ignore">` +
		`<card name="n_plus_one"><pre class="mermaid">flowchart LR` + "\n" + `  orders --> q1` + "\n" + `  orders --> q2</pre><p>N+1 queries in /orders</p></card>` +
		`<card name=diagram><pre class="mermaid">  graph TD` + "\n" + `  a --> b  </pre></card>` +
		`</booldeck></form>`
	elicitation := readOmpPrompt(t, ompForm(deck), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Equal(t, map[string][2]string{
		"card1": {"N+1 queries in /orders", "```mermaid\nflowchart LR\n  orders --> q1\n  orders --> q2\n```"},
		"card2": {"diagram", "```mermaid\ngraph TD\n  a --> b\n```"},
	}, askCardText(t, elicitation))

	form := `<form><p>The flow today:</p><pre><code class="language-mermaid">graph TD` + "\n" + `  a --> b</code></pre>` +
		`<label>Name <input name=name></label></form>`
	elicitation = readOmpPrompt(t, ompForm(form), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.JSONEq(t, `{"type":"object","properties":{"field1":{"title":"Name","description":"The flow today:\n\n`+"```mermaid\\ngraph TD\\n  a --> b\\n```"+`","type":"string"}},"required":[]}`, elicitation.GetSchemaJson())
}

// The questions show their context as Markdown too, so they draw a diagram as
// the form does.
func TestAskQuestionsDrawAMermaidDiagram(t *testing.T) {
	t.Parallel()
	questions := readOmpQuestions(t, ompForm(`<form><pre class="mermaid">`+"\n"+`graph TD`+"\n"+`  a --> b`+"\n"+`</pre>`+
		`<fieldset><legend>Logo</legend><label><input type=radio name=logo value=a>A</label><label><input type=radio name=logo value=b>B</label></fieldset></form>`))
	require.Len(t, questions, 1)
	assert.Equal(t, "Logo", questions[0].GetQuestion())
	assert.Equal(t, "```mermaid\ngraph TD\n  a --> b\n```", questions[0].GetContext())
}

// A <pre> is a Mermaid diagram when its class, or the class of its only
// element child when that child is a <code>, states mermaid or
// language-mermaid as a whole word, in any case (`mermaidSource`, omp
// 19.6.0). Any other <pre> is a code block of plain text. An empty diagram
// adds nothing to the context.
func TestAskMermaidSourceReadsTheClassesThatOmpReads(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pre     string
		diagram bool
	}{
		"a mermaid pre":                     {`<pre class="mermaid">graph TD</pre>`, true},
		"a mermaid pre of other classes":    {`<pre class="wide  MERMAID figure">graph TD</pre>`, true},
		"a language-mermaid pre":            {`<pre class="language-mermaid">graph TD</pre>`, true},
		"a language-mermaid code":           {`<pre><code class="language-mermaid">graph TD</code></pre>`, true},
		"a mermaid code beside text":        {`<pre> <code class="mermaid">graph TD</code></pre>`, true},
		"a mermaid code beside an element":  {`<pre><code class="mermaid">graph TD</code><b></b></pre>`, false},
		"a mermaid element that is no code": {`<pre><span class="mermaid">graph TD</span></pre>`, false},
		"a class that only starts with it":  {`<pre class="mermaidish">graph TD</pre>`, false},
		"a class of another language":       {`<pre class="language-mermaidx">graph TD</pre>`, false},
		"a plain pre":                       {`<pre>graph TD</pre>`, false},
	} {
		form := `<form>` + tc.pre + `<label>Name <input name=name></label></form>`
		elicitation := readOmpPrompt(t, ompForm(form), nil).GetElicitation()
		require.NotNil(t, elicitation, name)
		want := "```\\ngraph TD\\n```"
		if tc.diagram {
			want = "```mermaid\\ngraph TD\\n```"
		}
		assert.JSONEq(t, `{"type":"object","properties":{"field1":{"title":"Name","description":"`+want+`","type":"string"}},"required":[]}`, elicitation.GetSchemaJson(), name)
	}
	elicitation := readOmpPrompt(t, ompForm(`<form><pre class="mermaid">  </pre><label>Name <input name=name></label></form>`), nil).GetElicitation()
	require.NotNil(t, elicitation)
	assert.JSONEq(t, `{"type":"object","properties":{"field1":{"title":"Name","type":"string"}},"required":[]}`, elicitation.GetSchemaJson(), "an empty diagram")
}
