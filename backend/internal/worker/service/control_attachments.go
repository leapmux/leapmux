package service

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/uploads"
)

// attachmentSlot is one part of a decision that can carry files: the feedback
// of a permission or plan decision, or one question answer. text is the field
// that receives the paths of the files.
type attachmentSlot struct {
	text        *string
	attachments *[]*leapmuxv1.Attachment
}

// attachmentSlots returns each part of decision that can carry files. No other
// function knows which field of a decision holds them.
func attachmentSlots(decision *leapmuxv1.ControlDecision) []attachmentSlot {
	switch kind := decision.GetKind().(type) {
	case *leapmuxv1.ControlDecision_Permission:
		return []attachmentSlot{{&kind.Permission.Feedback, &kind.Permission.Attachments}}
	case *leapmuxv1.ControlDecision_Plan:
		return []attachmentSlot{{&kind.Plan.Feedback, &kind.Plan.Attachments}}
	case *leapmuxv1.ControlDecision_Question:
		slots := make([]attachmentSlot, 0, len(kind.Question.GetAnswers()))
		for _, answer := range kind.Question.GetAnswers() {
			slots = append(slots, attachmentSlot{&answer.CustomText, &answer.Attachments})
		}
		return slots
	default:
		return nil
	}
}

func decisionHasAttachments(decision *leapmuxv1.ControlDecision) bool {
	return slices.ContainsFunc(attachmentSlots(decision), func(slot attachmentSlot) bool { return len(*slot.attachments) > 0 })
}

// decisionTexts returns each text that the user wrote in decision.
func decisionTexts(decision *leapmuxv1.ControlDecision) []string {
	texts := []string{controlFeedback(decision)}
	for _, answer := range decision.GetQuestion().GetAnswers() {
		texts = append(texts, answer.GetCustomText())
	}
	return texts
}

// stageControlAttachments plans one upload batch for the files of every input,
// and replaces those files with their paths in the decisions. It writes nothing
// to disk. Without a file, it returns a zero Batch and changes nothing.
//
// It changes the decisions in place. The Worker decoded them for this one
// answer, and a copy would duplicate all of their files, up to 10 MiB. After an
// error, the caller must discard the decisions.
//
// The error is agent.ErrInvalidControlDecision for a decision that the Worker
// refuses, and any other error for a batch that the Worker cannot plan.
func stageControlAttachments(workingDir string, inputs []agent.ControlAnswerInput) (uploads.Batch, error) {
	if !slices.ContainsFunc(inputs, func(input agent.ControlAnswerInput) bool { return decisionHasAttachments(input.Decision) }) {
		return uploads.Batch{}, nil
	}
	var slots []attachmentSlot
	var attachments []*leapmuxv1.Attachment
	var textBytes int64
	for _, input := range inputs {
		if decisionHasAttachments(input.Decision) && input.Prompt.GetEditorPurpose() == leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE {
			return uploads.Batch{}, agent.InvalidControlDecision("this prompt does not accept file attachments")
		}
		for _, text := range decisionTexts(input.Decision) {
			textBytes += int64(len(text))
		}
		for _, slot := range attachmentSlots(input.Decision) {
			slots = append(slots, slot)
			attachments = append(attachments, *slot.attachments...)
		}
	}
	batch, err := planAttachmentBatch(workingDir, textBytes, attachments)
	if err != nil {
		return uploads.Batch{}, err
	}
	paths := batch.Paths()
	for _, slot := range slots {
		count := len(*slot.attachments)
		*slot.attachments = nil
		*slot.text = appendControlAttachmentPaths(*slot.text, paths[:count])
		paths = paths[count:]
	}
	return batch, nil
}

// planAttachmentBatch checks attachments against the limits of one input, which
// also holds textBytes of text, and plans a file for each one.
func planAttachmentBatch(workingDir string, textBytes int64, attachments []*leapmuxv1.Attachment) (uploads.Batch, error) {
	queued := make([]inputqueue.Attachment, len(attachments))
	for i, attachment := range attachments {
		queued[i] = inputqueue.Attachment{Filename: attachment.GetFilename(), MimeType: attachment.GetMimeType(), Data: attachment.GetData()}
	}
	if err := inputqueue.ValidateAttachments(textBytes, queued); err != nil {
		return uploads.Batch{}, agent.InvalidControlDecision("%s", err.Error())
	}
	taken := make(map[string]bool, len(attachments))
	files := make([]uploads.File, 0, len(attachments))
	// The kind selects the name only. An answer accepts every type of file.
	for _, attachment := range agent.ClassifyAttachments(attachments) {
		files = append(files, uploads.File{
			Leaf: uploads.FileNameForAttachment(attachment.Filename, attachment.MIMEType, attachment.Kind, taken),
			Data: attachment.Data,
		})
	}
	batch, err := uploads.PlanBatch(workingDir, files)
	if err != nil {
		return uploads.Batch{}, fmt.Errorf("plan control attachment upload: %w", err)
	}
	return batch, nil
}

// validateDecisionText checks each text of decision. Call it after
// stageControlAttachments, so that it also sees the paths of the files.
func validateDecisionText(decision *leapmuxv1.ControlDecision) error {
	for _, text := range decisionTexts(decision) {
		if strings.ContainsRune(text, '\x00') {
			return agent.InvalidControlDecision("the text of the answer contains a null character")
		}
		if len(text) > contracts.MaxAgentInputItemBytes {
			return agent.InvalidControlDecision("the text of the answer, with the paths of its files, exceeds the %d-byte input limit", contracts.MaxAgentInputItemBytes)
		}
	}
	return nil
}

// writeControlUploads writes the planned batch and returns the function that
// removes it again. That function logs a failed removal, because the answer
// already failed for another reason.
func writeControlUploads(batch uploads.Batch, attrs ...any) (discard func(), err error) {
	if err := batch.Write(); err != nil {
		return nil, fmt.Errorf("write control attachments: %w", err)
	}
	return func() {
		if err := batch.Remove(); err != nil {
			slog.Warn("remove rolled-back control attachments", append(attrs, "dir", batch.Dir(), "error", err)...)
		}
	}, nil
}

// appendControlAttachmentPaths joins existing text (trimmed with JavaScript
// whitespace rules) with a concise attachment path block.
func appendControlAttachmentPaths(existing string, paths []string) string {
	if len(paths) == 0 {
		return existing
	}
	return uploads.AppendPathList(agent.TrimJavaScriptSpace(existing),
		"Attached file (read with your tools):", "Attached files (read with your tools):", paths)
}
