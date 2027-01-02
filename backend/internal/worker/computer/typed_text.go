package computer

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

// maxTypedCharacters is the most Unicode code points that one request types. The
// companion serves one request after the other, so a shorter text lets it sooner see that
// the sender lost control.
const maxTypedCharacters = 500

// splitTypedText splits a text into parts of at most maxTypedCharacters. A visible
// character can have several code points, such as a flag, and it stays in one part. One
// that is longer than the limit is a part of its own. An empty text is one empty part.
func splitTypedText(text string) []string {
	if utf8.RuneCountInString(text) <= maxTypedCharacters {
		return []string{text}
	}
	var parts []string
	start, end, size := 0, 0, 0
	for rest, state := text, -1; rest != ""; {
		var cluster string
		cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		length := utf8.RuneCountInString(cluster)
		if size > 0 && size+length > maxTypedCharacters {
			parts = append(parts, text[start:end])
			start, size = end, 0
		}
		end += len(cluster)
		size += length
	}
	return append(parts, text[start:])
}

// typeText sends a text in parts, and admit runs directly before each of them. So a
// takeover, a pause or the end of the lease stops the text after the present part.
func (c *companionConn) typeText(ctx context.Context, request *computeripcv1.ExecuteActionRequest, admit func() error) (*computeripcv1.ExecuteActionResponse, actionOutcome, error) {
	text := request.GetAction().GetInput().GetType()
	parts := splitTypedText(text)
	var (
		reply   *computeripcv1.ExecuteActionResponse
		outcome actionOutcome
		typed   int
		doubt   *leapmuxv1.ComputerActionEffect
	)
	for i, part := range parts {
		partRequest := proto.CloneOf(request)
		partRequest.Action.Action = computeraction.Input(computeraction.Type(part)).GetAction()
		// The comparison of the screen is slow, and the last part shows whether text arrives.
		partRequest.VerifyEffect = request.GetVerifyEffect() && i == len(parts)-1
		var err error
		reply, outcome, err = c.sendAction(ctx, partRequest, admit)
		if err != nil {
			outcome, err = stoppedText(outcome, err, typed, text)
			return nil, outcome, err
		}
		typed += utf8.RuneCountInString(part)
		if effect := reply.GetEffect(); doubt == nil && effect.GetErrorMessage() != "" {
			doubt = effect
		}
	}
	if doubt != nil {
		// The effect of the last part says nothing about an earlier one.
		reply.Effect = doubt
	}
	return reply, outcome, nil
}

// stoppedText describes the failed request of a text, or of its part after the first typed
// characters. The companion can refuse a request after it typed a part of its text. Only
// the sender of the text gets the count, because the length of a secret must not reach the
// audit log.
func stoppedText(outcome actionOutcome, err error, typed int, text string) (actionOutcome, error) {
	var refusal *DomainError
	if errors.As(err, &refusal) {
		typed += refusal.typedCharacters
	}
	if typed == 0 {
		return outcome, err
	}
	if outcome != actionUnknown {
		outcome = actionInterrupted
	}
	if refusal == nil {
		return outcome, err // The request of the caller ended.
	}
	stopped := *refusal
	stopped.Message = fmt.Sprintf("The text stopped after %d of %d characters. %s", typed, utf8.RuneCountInString(text), refusal.Message)
	return outcome, &stopped
}
