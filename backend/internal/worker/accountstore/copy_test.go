package accountstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	hubstore "github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
)

// large is an object that takes most of a page.
func large(objectID string) *leapmuxv1.StoredObject {
	return text(objectID, objectID+strings.Repeat("x", seal.MaxChangeMessageSize*2/3))
}

// withLargeObjects returns a ready machine whose full copy has the given number of pages.
func withLargeObjects(t *testing.T, l *lab, pages int) *labMachine {
	t.Helper()
	m := l.machine()
	m.mustPass()
	for i := range pages {
		m.mustWrite(large(fmt.Sprintf("memory/large-%03d", i)))
	}
	return m
}

func TestCopy_WithSeveralPagesAndAStopAfterEachOne(t *testing.T) {
	t.Parallel()
	const pages = 3
	for stop := 1; stop <= pages; stop++ {
		t.Run(fmt.Sprintf("after page %d", stop), func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			source := withLargeObjects(t, l, pages)
			receiver := l.machine()
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			source.failsAt("copy-page", stop)
			require.Error(t, source.pass(context.Background()))
			source.restart()
			if stop < pages {
				require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy, "an unfinished copy counts as none")
				assert.Empty(t, receiver.st().objects)
			}
			source.mustPass()
			receiver.mustPass()
			requireSameObjects(t, source.st().objects, receiver.st().objects)
			assert.Zero(t, len(l.Copies()))
			assert.Zero(t, l.WaitingChanges())
		})
	}
}

func TestCopy_HoldsTheEarlierVersionsAndTheMarks(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := l.readyMachines(1)[0]
	source.mustWrite(text(noteA, "one"), text(noteB, "old"))
	source.mustWrite(deletion(noteB))
	l.Now = l.Now.Add(retention + time.Hour)
	source.mustWrite(text(noteA, "two"))
	source.mustWrite(text(noteC, "x"))
	source.mustWrite(deletion(noteC))
	receiver := l.machine()
	l.passAll()
	assert.Equal(t, []string{"one"}, receiver.earlier(noteA))
	assert.Equal(t, []string{"x"}, receiver.earlier(noteC))
	requireSameObjects(t, source.st().objects, receiver.st().objects)
	view, err := receiver.View(context.Background())
	require.NoError(t, err)
	assert.True(t, view.IsDeleted(noteB))
	receiver.restart()
	assert.Equal(t, []string{"one"}, receiver.earlier(noteA))
}

func TestCopy_TwoMachinesOfferOne(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	first := withLargeObjects(t, l, 2)
	second := l.machine()
	l.passAll()
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)

	// The first source stops after its first page.
	first.failsAt("copy-page", 1)
	require.Error(t, first.pass(context.Background()))
	second.calls.Keep = true
	second.mustPass()
	for _, req := range second.calls.Requests {
		assert.IsType(t, (*leapmuxv1.SyncAccountStoreRequest)(nil), req, "the other source has its claim")
	}
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)

	l.Now = l.Now.Add(hubstore.AccountCopyClaim + time.Millisecond)
	second.mustPass()
	receiver.mustPass()
	requireSameObjects(t, first.st().objects, receiver.st().objects)
}

func TestCopy_ThatDoesNotOpen(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := l.readyMachines(1)[0]
	source.mustWrite(text(noteA, "one"))
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	source.sealer.BreakCopy = true
	source.mustPass()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	assert.Equal(t, "(absent)", receiver.value(noteA))
	assert.Zero(t, len(l.Copies()), "the Hub deleted it, so another one can come")
	source.mustPass()
	receiver.mustPass()
	assert.Equal(t, "one", receiver.value(noteA))
}

func TestCopy_TheHubReplacesItMeanwhile(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := l.readyMachines(1)[0]
	source.mustWrite(text(noteA, "one"))
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	source.mustPass()
	receiver.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		resp.GetCopy().CopyId = "gone"
		resp.GetCopy().WrappedKey, _ = (&accountstoretest.Sealer{}).Wrap(nil, receiver.id, seal.PurposeAccountCopy, "gone", make([]byte, 32))
		receiver.calls.TamperSync = nil
	}
	receiver.mustPass()
	assert.Equal(t, "one", receiver.value(noteA))
}

func TestCopy_ChangesThatArriveMeanwhile(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := withLargeObjects(t, l, 2)
	other := l.machine()
	l.passAll()
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	wrote := false
	source.hook = func(step string) error {
		if step == "copy-page" && !wrote {
			wrote = true
			other.mustWrite(text(noteA, "during the copy"))
		}
		return nil
	}
	source.mustPass()
	require.True(t, wrote)
	receiver.mustPass()
	assert.Equal(t, "during the copy", receiver.value(noteA))
	source.mustPass()
	requireSameObjects(t, source.st().objects, receiver.st().objects)
}

func TestCopy_TooLargeNeverStopsTheChanges(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := l.readyMachines(1)[0]
	source.mustWrite(text(noteB, "one"))
	source.mustPass()
	body := strings.Repeat("x", seal.MaxChangeMessageSize-1024)
	source.store(func(tx *txn) error {
		for i := range maxCopyPages + 1 {
			objectID := fmt.Sprintf("memory/large-%03d", i)
			v := Version{Object: replacing(text(objectID, body), 1, ""), ChangeID: objectID[len("memory/"):], ChangedAt: at(1)}
			// The rows would take 270 MB, so only the memory has them.
			tx.objects[objectID] = v
		}
		return nil
	})
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	err := source.pass(context.Background())
	require.ErrorContains(t, err, "129 pages")
	assert.Zero(t, len(l.Copies()))
	outcome, err := source.writeNow("c1", text(noteA, "one"))
	require.NoError(t, err)
	assert.False(t, outcome.Waiting)
	assert.Equal(t, "one", source.value(noteA))
}

func TestReadCopy_RefusesADamagedPage(t *testing.T) {
	t.Parallel()
	stored := func(edit func(*leapmuxv1.StoredVersion)) *leapmuxv1.StoredVersion {
		v := storedVersion(made("one", "c1", 1, ""))
		if edit != nil {
			edit(v)
		}
		return v
	}
	for name, versions := range map[string][]*leapmuxv1.StoredVersion{
		"two present versions":        {stored(nil), stored(func(v *leapmuxv1.StoredVersion) { v.ChangeId = "c2" })},
		"an unknown kind of an ID":    {stored(func(v *leapmuxv1.StoredVersion) { v.Object.ObjectId = "other/a" })},
		"no change":                   {stored(func(v *leapmuxv1.StoredVersion) { v.ChangeId = "" })},
		"no time":                     {stored(func(v *leapmuxv1.StoredVersion) { v.ChangedAt = nil })},
		"no revision":                 {stored(func(v *leapmuxv1.StoredVersion) { v.Object.Revision = 0 })},
		"only an earlier version":     {stored(func(v *leapmuxv1.StoredVersion) { v.SupersededAt = v.ChangedAt })},
		"no object in one of the two": {stored(nil), {ChangeId: "c2"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			source := l.readyMachines(1)[0]
			source.mustWrite(text(noteA, "one"))
			receiver := l.machine()
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			source.mustPass()
			page, err := proto.Marshal(&leapmuxv1.AccountCopyPage{Versions: versions})
			require.NoError(t, err)
			var copyID string
			receiver.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
				if offer := resp.GetCopy(); offer != nil {
					copyID = offer.GetCopyId()
				}
			}
			receiver.calls.TamperPage = func(resp *leapmuxv1.GetAccountCopyPageResponse) {
				sealed, _, err := (&accountstoretest.Sealer{Hub: l.Hub}).SealCopy(l.Owner.String(), copyID, [][]byte{page})
				require.NoError(t, err)
				resp.Sealed = sealed[0]
			}
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			assert.Empty(t, receiver.st().objects)
			assert.Zero(t, len(l.Copies()))
		})
	}
}

// The Hub states how many pages a copy has, and this machine does not trust the number.
func TestReadCopy_RefusesAnOfferThatCannotBe(t *testing.T) {
	t.Parallel()
	for name, tamper := range map[string]func(*leapmuxv1.AccountCopyOffer){
		"no pages":                 func(offer *leapmuxv1.AccountCopyOffer) { offer.Pages = 0 },
		"too many pages":           func(offer *leapmuxv1.AccountCopyOffer) { offer.Pages = maxCopyPages + 1 },
		"a hash of another length": func(offer *leapmuxv1.AccountCopyOffer) { offer.Held.HistoryHash = offer.Held.HistoryHash[1:] },
		"a key of nobody":          func(offer *leapmuxv1.AccountCopyOffer) { offer.WrappedKey = []byte("nothing") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			source := l.readyMachines(1)[0]
			source.mustWrite(text(noteA, "one"))
			receiver := l.machine()
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			source.mustPass()
			receiver.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
				if offer := resp.GetCopy(); offer != nil {
					tamper(offer)
				}
			}
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			assert.Empty(t, receiver.st().objects)
			receiver.calls.TamperSync = nil
			source.mustPass()
			receiver.mustPass()
			assert.Equal(t, "one", receiver.value(noteA), "the next copy opens")
		})
	}
}

// A complete copy can be the only one when its source is gone. It then waits for its receiver
// for ever.
func TestCopy_TheOnlyOneOutlivesTheCleanup(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	desktop := l.machine()
	desktop.mustWrite(text(noteA, "one"))
	laptop := l.machine()
	require.ErrorIs(t, laptop.pass(context.Background()), ErrWaitsForCopy)
	desktop.mustPass() // Sends the full copy, and the laptop is already off.
	require.Len(t, l.Copies(), 1)
	require.True(t, l.Copies()[0].Complete)
	require.False(t, l.IsOnlyCopy(desktop.id), "the copy counts for the laptop")

	l.Now = l.Now.Add(retention + time.Hour)
	l.clean()
	assert.Empty(t, l.Copies(), "the desktop can send another one")
	require.ErrorIs(t, laptop.pass(context.Background()), ErrWaitsForCopy)
	desktop.mustPass()
	l.remove(desktop)
	l.Now = l.Now.Add(retention + time.Hour)
	l.clean()
	require.Len(t, l.Copies(), 1)
	assert.True(t, l.IsOnlyCopy(laptop.id))
	laptop.mustPass()
	assert.Equal(t, "one", laptop.value(noteA))
}
