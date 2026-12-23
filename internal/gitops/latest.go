package gitops

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/manifest"
)

var latestCommitTimeout = 30 * time.Second

func (r *RealPackageLoader) atLatest(installDir string, ref *manifest.DependencyReference, resolvedRef string) (bool, error) {
	key := installDir + "\x00" + resolvedRef
	latest, known := r.latest[key]
	if !known {
		var err error
		if latest, err = latestCommit(r.resolveCloneURL(ref), resolvedRef, ref.IsInsecure() && ref.HTTPApproved); err != nil {
			return false, err
		}
		if r.latest == nil {
			r.latest = make(map[string]string)
		}
		r.latest[key] = latest
	}
	head, err := ResolveCommit(installDir)
	return err == nil && head == latest, nil
}

func latestCommit(url, ref string, insecureHTTP bool) (string, error) {
	if err := validateCloneURL(url); err != nil {
		return "", err
	}
	if err := ValidateURLRewriteSafety(url); err != nil {
		return "", err
	}
	wanted := []string{"HEAD"}
	if ref != "" {
		wanted = []string{"refs/heads/" + ref, "refs/tags/" + ref + "^{}", "refs/tags/" + ref}
	}
	ctx, cancel := context.WithTimeout(context.Background(), latestCommitTimeout)
	defer cancel()
	hardened := cloneCommandFor(url, insecureHTTP, append([]string{"ls-remote", "--", url}, wanted...)...)
	cmd := exec.CommandContext(ctx, hardened.Args[0], hardened.Args[1:]...)
	cmd.Env = append(hardened.Env, "LC_ALL=C")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		reason := err.Error()
		var exit *exec.ExitError
		switch {
		case ctx.Err() != nil:
			reason = fmt.Sprintf("git ls-remote timed out after %s", latestCommitTimeout)
		case errors.As(err, &exit) && GitFailureReason(string(exit.Stderr)) != "":
			reason = GitFailureReason(string(exit.Stderr))
		}
		return "", fmt.Errorf("cannot check %s for a newer commit: %s", SanitizeGitOutput(url), reason)
	}
	commits := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if commit, name, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			commits[name] = commit
		}
	}
	for _, name := range wanted {
		if commit := commits[name]; commit != "" {
			return commit, nil
		}
	}
	if ref == "" {
		return "", fmt.Errorf("cannot check %s for a newer commit: the remote has no HEAD", SanitizeGitOutput(url))
	}
	return "", fmt.Errorf("cannot check %s for a newer commit: the remote has no branch or tag %q", SanitizeGitOutput(url), ref)
}
