package service

import (
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/id"
)

// reviewClaimDuration is longer than a send takes. When a client disappears during one, nobody
// can send or change its comments for this time.
const reviewClaimDuration = time.Minute

var (
	errReviewClaimed       = errors.New("another client sends these comments")
	errReviewDraftsChanged = errors.New("a comment is gone")
)

// reviewClaims reserves draft comments for one send at a time, so two devices never send the same
// one. The claims are only in memory. After a restart of the Worker, the input IDs still keep the
// same message from arriving twice.
//
// One case stays open: a client sends the comments and disappears before it deletes them. After
// the claim ends, another device can send them to a different agent, because the Worker cannot
// know that the first agent has them. That agent can run on another Worker.
//
// Each method holds the lock during its database call, so no claim starts between the check and
// the change.
type reviewClaims struct {
	mu sync.Mutex
	// held is keyed by the ID of the comment.
	held map[string]reviewClaim
}

type reviewClaim struct {
	id    string
	until time.Time
}

// otherHoldsLocked reports whether a claim other than claimID holds one of the comments.
func (c *reviewClaims) otherHoldsLocked(now time.Time, claimID string, comments []string) bool {
	return slices.ContainsFunc(comments, func(comment string) bool {
		claim, ok := c.held[comment]
		return ok && claim.id != claimID && now.Before(claim.until)
	})
}

// take claims the comments after read confirmed that they exist, and returns the ID of the claim.
func (c *reviewClaims) take(now time.Time, comments []string, read func() error) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.otherHoldsLocked(now, "", comments) {
		return "", errReviewClaimed
	}
	if err := read(); err != nil {
		return "", err
	}
	if c.held == nil {
		c.held = map[string]reviewClaim{}
	}
	for comment, claim := range c.held {
		if !now.Before(claim.until) {
			delete(c.held, comment)
		}
	}
	claim := reviewClaim{id: id.Generate(), until: now.Add(reviewClaimDuration)}
	for _, comment := range comments {
		c.held[comment] = claim
	}
	return claim.id, nil
}

// change runs apply, which changes or deletes the comments, unless another claim holds one of them.
func (c *reviewClaims) change(now time.Time, claimID string, comments []string, apply func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.otherHoldsLocked(now, claimID, comments) {
		return errReviewClaimed
	}
	return apply()
}

// release ends a claim. An unknown one already ended.
func (c *reviewClaims) release(claimID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for comment, claim := range c.held {
		if claim.id == claimID {
			delete(c.held, comment)
		}
	}
}
