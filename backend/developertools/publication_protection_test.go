package developertools

import (
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
)

func TestWindowsPublicationEvidenceKeepsTheReviewedProtection(t *testing.T) {
	step := &pb.SetupJournalStep{
		BeforeObjectId: "reviewed file", AfterIdentity: "reviewed file", ExpectedDigest: "intended bytes",
		WindowsInPlace: &pb.SetupWindowsInPlace{AccessFingerprint: "reviewed protection"},
	}
	live := observedFile{identity: fileIdentity{object: "reviewed file", links: 1}, digest: "intended bytes", protection: "reviewed protection"}
	assert.True(t, newContentMatches(live, step))
	live.protection = "changed protection"
	assert.False(t, newContentMatches(live, step), "changed protection prevents a successful receipt even with the same bytes and file ID")
}
