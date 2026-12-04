package developertools

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const windowsPendingDirectory = "pending-windows"

type windowsPendingWrite struct {
	namespace string
	operation string
}

func (p windowsPendingWrite) name() string { return p.namespace + "." + p.operation + ".pending" }

func (p windowsPendingWrite) path(account Account) string {
	return filepath.Join(account.stateRoot(), windowsPendingDirectory, p.name())
}

func (s journalStore) pendingWindowsWrite(j *pb.SetupJournal) windowsPendingWrite {
	return windowsPendingWrite{namespace: s.principal.namespace(s.account), operation: j.Receipt.OperationId}
}

func (s journalStore) retainPendingWindowsWrite(j *pb.SetupJournal) error {
	p := s.pendingWindowsWrite(j)
	path := p.path(s.account)
	err := p.verifyMarker(s.account)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return savePrivateBytes(path, []byte(p.name()), true)
}

func (p windowsPendingWrite) verifyMarker(account Account) error {
	raw, err := readPrivateBytes(p.path(account))
	if err != nil {
		return err
	}
	if string(raw) != p.name() {
		return ErrResultUnavailable
	}
	return nil
}

func pendingWindowsWrites(account Account) ([]windowsPendingWrite, error) {
	p, err := privateParent(filepath.Join(account.stateRoot(), windowsPendingDirectory, "listing"), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer p.parent.close()
	names, err := p.parent.dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	var result []windowsPendingWrite
	var invalid error
	for _, name := range names {
		base, pending := strings.CutSuffix(name, ".pending")
		if !pending {
			continue
		}
		namespace, operation, _ := strings.Cut(base, ".")
		if len(namespace) != 64 || !canonicalUUID(operation) {
			invalid = ErrResultUnavailable
			continue
		}
		if _, err := hex.DecodeString(namespace); err != nil {
			invalid = ErrResultUnavailable
			continue
		}
		result = append(result, windowsPendingWrite{namespace: namespace, operation: operation})
	}
	return result, invalid
}

func (p windowsPendingWrite) journal(account Account) (*pb.SetupJournal, Principal, error) {
	if err := p.verifyMarker(account); err != nil {
		return nil, Principal{}, err
	}
	j := new(pb.SetupJournal)
	if err := readPrivateRecord(filepath.Join(account.stateRoot(), "operations", p.namespace, p.operation+".pb"), j); err != nil {
		return nil, Principal{}, errors.Join(ErrResultUnavailable, err)
	}
	owner, err := journalPrincipal(account, j)
	if err != nil || !owner.ownsJournal(account, j, p.operation) || owner.namespace(account) != p.namespace {
		return nil, Principal{}, ErrResultUnavailable
	}
	// Use the normal admission reader to verify the saved journal's revision.
	j, err = (journalStore{account: account, principal: owner}).load(p.operation)
	return j, owner, err
}

func (w fileWriter) clearSettledWindowsWrite() error {
	if slices.ContainsFunc(w.journal.Steps, startedWindowsFile) {
		return nil
	}
	return w.store.pendingWindowsWrite(w.journal).removeMarker(w.store.account)
}

func (p windowsPendingWrite) removeMarker(account Account) error {
	path := p.path(account)
	err := p.verifyMarker(account)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	parent, err := privateParent(path, false)
	if err != nil {
		return err
	}
	defer parent.parent.close()
	return parent.write(func(dir *os.File, leaf string) error {
		return errors.Join(removePrivateEntry(dir, leaf), syncDirectoryHandle(dir))
	})
}
