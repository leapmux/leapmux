package service

import (
	"context"
	"regexp"
	"strings"

	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// inspectGitPublication compares the local source with the fetched tracking
// ref for the destination of a source-only push to origin.
func inspectGitPublication(ctx context.Context, dir, branch string) *leapmuxv1.GitPublication {
	result := &leapmuxv1.GitPublication{State: leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_UNAVAILABLE}
	if strings.Contains(branch, "=") {
		// Git's -c argument uses the first '=' as the key/value separator.
		return result
	}

	branchKey := "branch." + branch
	config, err := readGitConfigValues(ctx, dir, `^(push\.default|remote\.origin\.(fetch|mirror)|`+regexp.QuoteMeta(branchKey)+`\.merge)$`)
	if err != nil {
		return result
	}
	if mirror := config["remote.origin.mirror"]; len(mirror) != 0 {
		switch strings.ToLower(mirror[len(mirror)-1]) {
		case "0", "false", "no", "off":
		default:
			// Git rejects an explicit branch refspec for a mirror push.
			return result
		}
	}

	source := "refs/heads/" + branch
	// Use Git's push refspec resolver even when the branch's usual push remote
	// differs. The Push action explicitly specifies origin.
	row, err := exactRefFields(ctx, dir, source, "%(objectname)%09%(push:remoteref)", "-c", branchKey+".pushRemote=origin")
	if err != nil || row == "" {
		return result
	}
	localTip, destination, ok := strings.Cut(row, "\t")
	if !ok || localTip == "" {
		return result
	}
	if destination == "" {
		destination = source
		if defaults := config["push.default"]; len(defaults) != 0 {
			switch strings.ToLower(defaults[len(defaults)-1]) {
			case "upstream", "tracking":
				if merge := config[branchKey+".merge"]; len(merge) == 1 && merge[0] != "" {
					destination = merge[0]
				}
			}
		}
	}
	if !strings.HasPrefix(destination, "refs/") {
		// Git can resolve an unqualified destination using the advertised
		// remote refs. An offline inspection has no such advertisement.
		return result
	}
	result.DestinationRef = destination

	trackingRef := publicationTrackingRef(destination, config["remote.origin.fetch"])
	if trackingRef == "" {
		return result
	}
	fetchedTip, err := exactRefFields(ctx, dir, trackingRef, "%(objectname)")
	if err != nil || !originFetchRecordsPushTarget(ctx, dir) {
		return result
	}
	switch fetchedTip {
	case "":
		result.State = leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_NOT_FETCHED
	case localTip:
		result.State = leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_UP_TO_DATE
	default:
		result.State = leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_DIFFERENT
	}
	return result
}

// exactRefFields ignores slash descendants that for-each-ref can also return.
func exactRefFields(ctx context.Context, dir, ref, format string, configArgs ...string) (string, error) {
	args := append(configArgs, "for-each-ref", "--format=%(refname)%09"+format, "--", ref)
	out, err := gitutil.Output(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if name, fields, ok := strings.Cut(line, "\t"); ok && name == ref {
			return strings.TrimSuffix(fields, "\r"), nil
		}
	}
	return "", nil
}

// publicationTrackingRef finds the first fetch mapping for the remote ref.
// An exclusion takes precedence over every positive mapping.
func publicationTrackingRef(remoteRef string, refspecs []string) string {
	for _, refspec := range refspecs {
		if pattern, excluded := strings.CutPrefix(refspec, "^"); excluded {
			if _, matches := matchFetchSource(remoteRef, pattern); matches {
				return ""
			}
		}
	}
	for _, refspec := range refspecs {
		source, tracking, ok := strings.Cut(strings.TrimPrefix(refspec, "+"), ":")
		if !ok || !strings.HasPrefix(tracking, "refs/") {
			continue
		}
		if matched, matches := matchFetchSource(remoteRef, source); matches {
			return strings.Replace(tracking, "*", matched, 1)
		}
	}
	return ""
}

func matchFetchSource(ref, pattern string) (string, bool) {
	prefix, suffix, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return "", ref == pattern
	}
	if !strings.HasPrefix(ref, prefix) || !strings.HasSuffix(ref, suffix) || len(ref) < len(prefix)+len(suffix) {
		return "", false
	}
	return ref[len(prefix) : len(ref)-len(suffix)], true
}

// Tracking refs can only describe every push target when the fetch and push
// URLs agree. Git expands insteadOf and pushInsteadOf in remote get-url.
func originFetchRecordsPushTarget(ctx context.Context, dir string) bool {
	var fetchURL, pushURLs string
	var queries errgroup.Group
	queries.Go(func() error {
		var err error
		fetchURL, err = gitutil.Output(ctx, dir, "remote", "get-url", "origin")
		return err
	})
	queries.Go(func() error {
		var err error
		pushURLs, err = gitutil.Output(ctx, dir, "remote", "get-url", "--push", "--all", "origin")
		return err
	})
	if queries.Wait() != nil {
		return false
	}
	fetchURL = strings.TrimRight(fetchURL, "\r\n")
	if fetchURL == "" {
		return false
	}
	for _, target := range strings.Split(strings.TrimSuffix(pushURLs, "\n"), "\n") {
		if strings.TrimSuffix(target, "\r") != fetchURL {
			return false
		}
	}
	return true
}
