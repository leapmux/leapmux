package ohmypi

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// askNativeContext is a context as omp states it to a host that cannot draw
// the form (`fieldContexts` and `cardContext`, omp 19.6.0): the text of its
// parts between blank lines.
func askNativeContext(context askContext) string {
	parts := make([]string, len(context))
	for index, part := range context {
		parts[index] = part.text
	}
	return strings.Join(parts, "\n\n")
}

func TestAskHTMLMatchesNativeQuestionContexts(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/ask_form_context_conformance.json")
	require.NoError(t, err)
	type question struct {
		ID       string `json:"id"`
		Question string `json:"question"`
		Context  string `json:"context"`
	}
	var corpus struct {
		Cases []struct {
			Name      string     `json:"name"`
			HTML      string     `json:"html"`
			Questions []question `json:"questions"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	for _, example := range corpus.Cases {
		t.Run(example.Name, func(t *testing.T) {
			t.Parallel()
			actual, err := readAskChoiceQuestions(askFormRequest{markup: example.HTML})
			require.NoError(t, err)
			questions := make([]question, 0, len(actual))
			for _, read := range actual {
				questions = append(questions, question{ID: read.ID, Question: read.Question, Context: askNativeContext(read.Context)})
			}
			assert.Equal(t, example.Questions, questions)
		})
	}
}

func TestAskHTMLRefusesAmplifiedChoiceMetadata(t *testing.T) {
	t.Parallel()
	const controls = 64
	label := strings.Repeat("x", contracts.MaxMessageSize/controls)
	markup := "<form><label>" + label + strings.Repeat(`<input type=checkbox name=target value=x>`, controls) + "</label></form>"
	questions, err := readAskChoiceQuestions(askFormRequest{markup: markup})
	require.ErrorContains(t, err, "message limit")
	assert.Nil(t, questions, "an oversized form reads as an unrecognized request")
}

func TestAskHTMLRefusesInputBeyondTheWorkerMessageLimit(t *testing.T) {
	t.Parallel()
	questions, err := readAskChoiceQuestions(askFormRequest{markup: strings.Repeat(" ", contracts.MaxMessageSize+1)})
	require.ErrorContains(t, err, "message limit")
	assert.Nil(t, questions)
}

// The fields and the cards of each form match what omp 19.6.0's own form
// parser reads (testdata/ask_form_conformance.json): text fields, choice
// fields, tables of controls and swipe decks. The context of a card that
// shows a picture holds a note for each picture that the Worker cannot draw,
// and omp's own context of it is the rest.
func TestAskHTMLMatchesNativeFormFields(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/ask_form_conformance.json")
	require.NoError(t, err)
	type option struct {
		Value    string `json:"value"`
		Label    string `json:"label"`
		Checked  bool   `json:"checked"`
		Disabled bool   `json:"disabled"`
	}
	type field struct {
		Name        string   `json:"name"`
		Kind        string   `json:"kind"`
		Question    string   `json:"question"`
		Context     string   `json:"context"`
		Required    bool     `json:"required"`
		Type        string   `json:"type"`
		Multiline   bool     `json:"multiline"`
		Value       string   `json:"value"`
		Placeholder string   `json:"placeholder"`
		Min         *float64 `json:"min"`
		Max         *float64 `json:"max"`
		MinLength   *float64 `json:"minLength"`
		MaxLength   *float64 `json:"maxLength"`
		Multi       bool     `json:"multi"`
		Other       bool     `json:"other"`
		Options     []option `json:"options"`
	}
	type card struct {
		Name     string `json:"name"`
		Question string `json:"question"`
		Context  string `json:"context"`
		Yes      string `json:"yes"`
		No       string `json:"no"`
		Pictures bool   `json:"pictures"`
	}
	var corpus struct {
		Cases []struct {
			Name   string  `json:"name"`
			HTML   string  `json:"html"`
			Fields []field `json:"fields"`
			Cards  []card  `json:"cards"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	for _, example := range corpus.Cases {
		t.Run(example.Name, func(t *testing.T) {
			t.Parallel()
			form, err := readAskForm(askFormRequest{markup: example.HTML})
			require.NoError(t, err)
			fields := make([]field, 0, len(form.fields))
			for _, read := range form.fields {
				if text := read.text; text != nil {
					fields = append(fields, field{
						Name: text.ID, Kind: "text", Question: text.Question, Context: askNativeContext(text.Context), Required: text.Required,
						Type: text.InputType, Multiline: text.InputType == "textarea", Value: text.Value, Placeholder: text.Placeholder,
						Min: text.Min, Max: text.Max, MinLength: text.MinLength, MaxLength: text.MaxLength,
					})
					continue
				}
				choice := read.choice
				// omp's options are the native ones, the disabled ones included,
				// so they are rebuilt from the values and the checked indices.
				options := make([]option, len(choice.nativeValues))
				for index, value := range choice.nativeValues {
					options[index] = option{Value: value, Disabled: true}
				}
				for _, offered := range choice.Options {
					index, err := strconv.Atoi(offered.Value)
					require.NoError(t, err)
					options[index].Label, options[index].Disabled = offered.Label, false
				}
				for _, selected := range choice.InitialSelections {
					index, err := strconv.Atoi(selected)
					require.NoError(t, err)
					options[index].Checked = true
				}
				fields = append(fields, field{
					Name: choice.ID, Kind: "choice", Question: choice.Question, Context: askNativeContext(choice.Context), Required: choice.Required,
					Multi: choice.Multi, Other: choice.AllowCustomText, Options: options,
				})
			}
			expected := slices.Clone(example.Fields)
			for index := range expected {
				// A disabled option offers no label to the reader.
				for at := range expected[index].Options {
					if expected[index].Options[at].Disabled {
						expected[index].Options[at].Label = ""
					}
				}
			}
			assert.Equal(t, expected, fields)
			cards := make([]card, 0, len(form.cards))
			for _, read := range form.cards {
				// omp's context of a card leaves out its pictures, where the
				// Worker notes each picture that it cannot draw.
				parts := strings.Split(askNativeContext(read.Context), "\n\n")
				native := slices.DeleteFunc(slices.Clone(parts), func(part string) bool { return strings.HasPrefix(part, "[LeapMux cannot show ") })
				cards = append(cards, card{
					Name: read.ID, Question: read.Question, Context: strings.Join(native, "\n\n"), Yes: read.Yes, No: read.No,
					Pictures: len(read.Pictures) > 0 || len(native) < len(parts),
				})
			}
			assert.Equal(t, example.Cards, cards)
		})
	}
}
