package runner

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

func buildRepoCloneURL(coreEdgeURL, coreTenantID, coreRepoID, repoID string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(coreEdgeURL), "/")
	if base == "" {
		return "", fmt.Errorf("core edge URL is empty")
	}
	ct := strings.TrimSpace(coreTenantID)
	cr := strings.TrimSpace(coreRepoID)
	if ct == "" || cr == "" {
		trimmed := strings.TrimSpace(repoID)
		if idx := strings.LastIndex(trimmed, "/"); idx > 0 && idx < len(trimmed)-1 {
			if ct == "" {
				ct = trimmed[:idx]
			}
			if cr == "" {
				cr = trimmed[idx+1:]
			}
		}
	}
	if !isSafeCloneSegment(ct) || !isSafeCloneSegment(cr) {
		return "", fmt.Errorf("invalid repository clone keys (%q, %q)", ct, cr)
	}
	return base + "/" + url.PathEscape(ct) + "/" + url.PathEscape(cr) + ".git", nil
}

func isSafeCloneSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "-") {
		return false
	}
	return !strings.ContainsAny(s, "/\\\x00")
}

// checkoutCommit initializes workspaceDir as a clean git repository, fetches the target commit
// using an ephemeral http.extraHeader (never persisted to .git/config), and checks out detached HEAD.
func checkoutCommit(ctx context.Context, workspaceDir, repoURL, authToken, refName, commitOID string, onLog func(line string)) error {
	commitOID = strings.TrimSpace(commitOID)
	refName = strings.TrimSpace(refName)
	if commitOID == "" && refName == "" {
		return fmt.Errorf("checkout requires commit_oid or ref_name")
	}

	if err := runGitCmd(ctx, workspaceDir, "init", "-q"); err != nil {
		return fmt.Errorf("git init: %w", err)
	}

	if onLog != nil {
		onLog(fmt.Sprintf("Checking out %s (%s)", commitOID, refName))
	}

	fetchedDirect, err := fetchCommitIntoGitDir(ctx, workspaceDir, repoURL, authToken, refName, commitOID)
	if err != nil {
		return err
	}

	checkoutTarget := "FETCH_HEAD"
	if !fetchedDirect && commitOID != "" {
		checkoutTarget = commitOID
	}
	if err := runGitCmd(ctx, workspaceDir, "checkout", "-q", "--detach", checkoutTarget); err != nil {
		return fmt.Errorf("git checkout %s: %w", checkoutTarget, err)
	}
	return nil
}

// fetchCommitIntoGitDir performs a shallow fetch of commitOID (or fallback refName) into an
// already-initialized working or bare git directory using an ephemeral Authorization header.
func fetchCommitIntoGitDir(ctx context.Context, gitDir, repoURL, authToken, refName, commitOID string) (fetchedDirect bool, err error) {
	commitOID = strings.TrimSpace(commitOID)
	refName = strings.TrimSpace(refName)

	fetchBaseArgs := []string{"-c", "credential.helper=", "-c", "core.askPass=true"}
	if authToken != "" {
		fetchBaseArgs = append(fetchBaseArgs, "-c", "http.extraHeader=Authorization: Bearer "+authToken)
	}

	var firstErr error
	if commitOID != "" {
		args := append(append([]string(nil), fetchBaseArgs...), "fetch", "--depth=1", "--no-tags", repoURL, commitOID)
		if err := runGitCmd(ctx, gitDir, args...); err == nil {
			return true, nil
		} else {
			firstErr = err
		}
	}

	if refName == "" {
		return false, fmt.Errorf("git fetch %s: %w", commitOID, firstErr)
	}
	args := append(append([]string(nil), fetchBaseArgs...), "fetch", "--no-tags", repoURL, refName)
	if err := runGitCmd(ctx, gitDir, args...); err != nil {
		return false, fmt.Errorf("git fetch %s: %w", refName, err)
	}
	return false, nil
}

func runGitCmd(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...) //#nosec G204,G702 -- fixed git binary with validated arguments
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}
