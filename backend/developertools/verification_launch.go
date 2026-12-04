package developertools

import (
	"errors"
	"os"
)

func openVerificationExecutable(executable verificationExecutable) (*os.File, error) {
	parent, err := inspectParent(executable.resolved)
	if err != nil {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return nil, ErrReviewChanged
	}
	file, err := openVerificationProgram(parent, executable.resolved)
	if err != nil {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	identity, err := inspectIdentity(file)
	if err != nil || identity != executable.object.identity {
		_ = file.Close()
		return nil, errors.Join(ErrReviewChanged, err)
	}
	return file, nil
}
