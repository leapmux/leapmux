package service

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/controlprompt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/uploads"
)

type controlAttachmentItem struct {
	reqInput  agent.ControlRequestInput
	requestID string
	prompt    *leapmuxv1.ControlPrompt
	decision  *leapmuxv1.ControlDecision
}

type stagedAttachmentSlot struct {
	itemIndex   int
	answerIndex int // -1 for permission/plan refusal feedback; >= 0 for QuestionAnswer index
	start       int
	count       int
}

// decisionHasAttachments reports whether decision carries any file attachments.
func decisionHasAttachments(decision *leapmuxv1.ControlDecision) bool {
	switch kind := decision.GetKind().(type) {
	case *leapmuxv1.ControlDecision_Permission:
		return len(kind.Permission.GetAttachments()) > 0
	case *leapmuxv1.ControlDecision_Plan:
		return len(kind.Plan.GetAttachments()) > 0
	case *leapmuxv1.ControlDecision_Question:
		for _, answer := range kind.Question.GetAnswers() {
			if len(answer.GetAttachments()) > 0 {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// rawRefusalHasAttachments reports whether a permission or plan decision
// carries file attachments.
func rawRefusalHasAttachments(decision *leapmuxv1.ControlDecision) bool {
	switch kind := decision.GetKind().(type) {
	case *leapmuxv1.ControlDecision_Permission:
		return len(kind.Permission.GetAttachments()) > 0
	case *leapmuxv1.ControlDecision_Plan:
		return len(kind.Plan.GetAttachments()) > 0
	default:
		return false
	}
}

// stageControlDecisionAttachments validates and plans upload staging for one
// control decision without writing to disk. When no attachments are present, it
// returns decision unchanged with a zero Batch.
func stageControlDecisionAttachments(
	workingDir string,
	reqInput agent.ControlRequestInput,
	requestID string,
	prompt *leapmuxv1.ControlPrompt,
	decision *leapmuxv1.ControlDecision,
) (*leapmuxv1.ControlDecision, uploads.Batch, error) {
	staged, batch, err := stageControlGroupAttachments(workingDir, []controlAttachmentItem{{
		reqInput:  reqInput,
		requestID: requestID,
		prompt:    prompt,
		decision:  decision,
	}})
	if err != nil {
		return nil, uploads.Batch{}, err
	}
	return staged[0], batch, nil
}

// stageControlGroupAttachments validates and plans one shared upload batch
// across all items in a control answer or grouped question answer without
// writing to disk.
func stageControlGroupAttachments(
	workingDir string,
	items []controlAttachmentItem,
) ([]*leapmuxv1.ControlDecision, uploads.Batch, error) {
	anyAttachments := false
	for _, item := range items {
		if decisionHasAttachments(item.decision) {
			anyAttachments = true
			break
		}
	}
	if !anyAttachments {
		decisions := make([]*leapmuxv1.ControlDecision, len(items))
		for i, item := range items {
			decisions[i] = item.decision
		}
		return decisions, uploads.Batch{}, nil
	}

	var totalTextBytes int64
	var allProto []*leapmuxv1.Attachment
	var allQueue []inputqueue.Attachment
	var slots []stagedAttachmentSlot

	collectAttachments := func(itemIndex, answerIndex int, text string, attachments []*leapmuxv1.Attachment) error {
		if strings.ContainsRune(text, '\x00') {
			return agent.InvalidControlDecision("input text contains a null character")
		}
		totalTextBytes += int64(len(text))
		if len(attachments) == 0 {
			return nil
		}
		start := len(allProto)
		for _, att := range attachments {
			if att == nil {
				return agent.InvalidControlDecision("attachment metadata is invalid")
			}
			allProto = append(allProto, att)
			allQueue = append(allQueue, inputqueue.Attachment{
				Filename: att.GetFilename(),
				MimeType: att.GetMimeType(),
				Data:     att.GetData(),
			})
		}
		slots = append(slots, stagedAttachmentSlot{
			itemIndex:   itemIndex,
			answerIndex: answerIndex,
			start:       start,
			count:       len(attachments),
		})
		return nil
	}

	// Step 1 & 2: prompt eligibility, null-byte checks, attachment collection.
	for i, item := range items {
		if decisionHasAttachments(item.decision) {
			if controlprompt.AsksSecret(item.prompt) {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("secret prompts do not accept file attachments")
			}
			if item.prompt.GetEditorPurpose() == leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("this prompt does not accept file attachments")
			}
		}
		switch kind := item.decision.GetKind().(type) {
		case *leapmuxv1.ControlDecision_Permission:
			if err := collectAttachments(i, -1, kind.Permission.GetFeedback(), kind.Permission.GetAttachments()); err != nil {
				return nil, uploads.Batch{}, err
			}
		case *leapmuxv1.ControlDecision_Plan:
			if err := collectAttachments(i, -1, kind.Plan.GetFeedback(), kind.Plan.GetAttachments()); err != nil {
				return nil, uploads.Batch{}, err
			}
		case *leapmuxv1.ControlDecision_Question:
			if strings.ContainsRune(kind.Question.GetFeedback(), '\x00') {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("input text contains a null character")
			}
			totalTextBytes += int64(len(kind.Question.GetFeedback()))
			for j, answer := range kind.Question.GetAnswers() {
				if err := collectAttachments(i, j, answer.GetCustomText(), answer.GetAttachments()); err != nil {
					return nil, uploads.Batch{}, err
				}
			}
		}
	}

	if err := inputqueue.ValidateAttachments(totalTextBytes, allQueue); err != nil {
		return nil, uploads.Batch{}, agent.InvalidControlDecision("%s", err.Error())
	}

	// Step 3: validate each raw decision against its prompt before planning any upload.
	for _, item := range items {
		if !decisionHasAttachments(item.decision) {
			continue
		}
		input := agent.ControlAnswerInput{
			Request:   item.reqInput,
			RequestID: item.requestID,
			Prompt:    item.prompt,
			Decision:  item.decision,
		}
		switch item.prompt.GetKind().(type) {
		case *leapmuxv1.ControlPrompt_Question:
			if _, _, err := agent.QuestionDecisionOf(input); err != nil {
				return nil, uploads.Batch{}, err
			}
		case *leapmuxv1.ControlPrompt_Permission:
			if _, _, err := agent.PermissionDecisionOf(input); err != nil {
				return nil, uploads.Batch{}, err
			}
		case *leapmuxv1.ControlPrompt_Plan:
			if _, err := agent.PlanDecisionOf(input); err != nil {
				return nil, uploads.Batch{}, err
			}
		default:
			return nil, uploads.Batch{}, agent.InvalidControlDecision("this prompt does not accept file attachments")
		}
	}

	// Step 4: classify for naming only and plan one shared upload batch.
	classified := agent.ClassifyAttachments(allProto)
	taken := make(map[string]bool, len(classified))
	files := make([]uploads.File, len(classified))
	for i, att := range classified {
		files[i] = uploads.File{
			Leaf: uploads.FileNameForAttachment(att.Filename, att.MIMEType, att.Kind, taken),
			Data: att.Data,
		}
	}
	batch, err := uploads.PlanBatch(workingDir, files)
	if err != nil {
		return nil, uploads.Batch{}, fmt.Errorf("plan control attachment upload: %w", err)
	}
	paths := batch.Paths()

	// Step 5 & 6: clone decisions, clear raw attachment bytes, append path blocks,
	// and check post-expansion text lengths.
	staged := make([]*leapmuxv1.ControlDecision, len(items))
	for i, item := range items {
		staged[i] = proto.CloneOf(item.decision)
	}
	for _, slot := range slots {
		slotPaths := paths[slot.start : slot.start+slot.count]
		switch kind := staged[slot.itemIndex].GetKind().(type) {
		case *leapmuxv1.ControlDecision_Permission:
			kind.Permission.Attachments = nil
			kind.Permission.Feedback = appendControlAttachmentPaths(kind.Permission.GetFeedback(), slotPaths)
			if len(kind.Permission.Feedback) > contracts.MaxAgentInputItemBytes {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("refusal feedback with attachment paths exceeds the %d-byte input limit", contracts.MaxAgentInputItemBytes)
			}
		case *leapmuxv1.ControlDecision_Plan:
			kind.Plan.Attachments = nil
			kind.Plan.Feedback = appendControlAttachmentPaths(kind.Plan.GetFeedback(), slotPaths)
			if len(kind.Plan.Feedback) > contracts.MaxAgentInputItemBytes {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("refusal feedback with attachment paths exceeds the %d-byte input limit", contracts.MaxAgentInputItemBytes)
			}
		case *leapmuxv1.ControlDecision_Question:
			answer := kind.Question.Answers[slot.answerIndex]
			answer.Attachments = nil
			answer.CustomText = appendControlAttachmentPaths(answer.GetCustomText(), slotPaths)
			if len(answer.CustomText) > contracts.MaxAgentInputItemBytes {
				return nil, uploads.Batch{}, agent.InvalidControlDecision("question answer with attachment paths exceeds the %d-byte input limit", contracts.MaxAgentInputItemBytes)
			}
		}
	}

	return staged, batch, nil
}

// appendControlAttachmentPaths joins existing text (trimmed with JavaScript
// whitespace rules) with a concise attachment path block.
func appendControlAttachmentPaths(existing string, paths []string) string {
	if len(paths) == 0 {
		return existing
	}
	var b strings.Builder
	if trimmed := agent.TrimJavaScriptSpace(existing); trimmed != "" {
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	}
	if len(paths) == 1 {
		b.WriteString("Attached file (read with your tools):")
	} else {
		b.WriteString("Attached files (read with your tools):")
	}
	for _, path := range paths {
		b.WriteString("\n- ")
		b.WriteString(path)
	}
	return b.String()
}
