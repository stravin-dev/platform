package review

import (
	"context"
	"fmt"
	"strings"

	"stravin.dev/platform/pkg/tenant"
)

// ResolvedRefPath is the result of splitting an unencoded "<ref>/<path...>" tail
// against a repository's known refs using longest-prefix matching.
type ResolvedRefPath struct {
	Ref     string `json:"ref"`
	Path    string `json:"path"`
	FullRef string `json:"full_ref,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// ShortenRefName strips leading "refs/heads/" or "refs/tags/" from a Git ref name.
func ShortenRefName(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if strings.HasPrefix(trimmed, "refs/heads/") {
		return strings.TrimPrefix(trimmed, "refs/heads/")
	}
	if strings.HasPrefix(trimmed, "refs/tags/") {
		return strings.TrimPrefix(trimmed, "refs/tags/")
	}
	return trimmed
}

// ValidateRefPathTail strictly rejects empty tails, leading slashes, NUL bytes,
// backslashes, and ".", "..", empty, or leading-"-" path segments.
func ValidateRefPathTail(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: ref path is required", ErrInvalidArgument)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrInvalidArgument)
	}
	if strings.Contains(raw, "\\") {
		return "", fmt.Errorf("%w: path contains backslash", ErrInvalidArgument)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: path must not start with '/'", ErrInvalidArgument)
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" {
		return "", fmt.Errorf("%w: ref path is required", ErrInvalidArgument)
	}
	segments := strings.Split(trimmed, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment %q", ErrInvalidArgument, seg)
		}
		if strings.HasPrefix(seg, "-") {
			return "", fmt.Errorf("%w: path segment must not start with '-'", ErrInvalidArgument)
		}
	}
	return strings.Join(segments, "/"), nil
}

type refCandidate struct {
	ref     string
	fullRef string
	kind    string
}

// ResolveRefAndPath splits an unencoded "<ref>/<path...>" tail against a repository's
// known refs using longest-prefix matching.
//
// Rules:
//  1. Validate tail strictly against path traversal, NUL bytes, and leading slashes.
//  2. Match the longest existing branch/tag short name or full ref name (e.g., "refs/heads/...")
//     on "/" segment boundaries.
//  3. If no known ref matches, fall back to legacy "refs/(heads|tags)/<name>" if present,
//     otherwise split on the first "/" (handling commit SHAs and unknown refs).
func ResolveRefAndPath(tail string, refs []RefEntry) (*ResolvedRefPath, error) {
	cleaned, err := ValidateRefPathTail(tail)
	if err != nil {
		return nil, err
	}

	candidates := make(map[string]refCandidate, len(refs)*2)
	for _, r := range refs {
		full := strings.TrimSpace(r.Name)
		short := strings.TrimSpace(r.ShortName)
		if short == "" && full != "" {
			short = ShortenRefName(full)
		}
		if full != "" {
			if existing, exists := candidates[full]; !exists || (existing.kind != "branch" && r.Kind == "branch") {
				candidates[full] = refCandidate{ref: full, fullRef: full, kind: r.Kind}
			}
		}
		if short != "" {
			if existing, exists := candidates[short]; !exists || (existing.kind != "branch" && r.Kind == "branch") {
				candidates[short] = refCandidate{ref: short, fullRef: full, kind: r.Kind}
			}
		}
	}

	segments := strings.Split(cleaned, "/")
	for i := len(segments); i >= 1; i-- {
		prefix := strings.Join(segments[:i], "/")
		if match, ok := candidates[prefix]; ok {
			restPath := strings.Join(segments[i:], "/")
			cleanRef, rErr := ValidateRefName(match.ref)
			if rErr != nil {
				return nil, rErr
			}
			cleanPath, pErr := ValidateRepoPath(restPath)
			if pErr != nil {
				return nil, pErr
			}
			return &ResolvedRefPath{
				Ref:     cleanRef,
				Path:    cleanPath,
				FullRef: match.fullRef,
				Kind:    match.kind,
			}, nil
		}
	}

	// Fallback when no known ref matched: preserve unencoded refs/heads/<name> or refs/tags/<name>,
	// otherwise treat the first segment as the ref (e.g., commit SHA) and the rest as the path.
	var fallbackRef, fallbackPath string
	if len(segments) >= 3 && segments[0] == "refs" && (segments[1] == "heads" || segments[1] == "tags") {
		fallbackRef = strings.Join(segments[:3], "/")
		fallbackPath = strings.Join(segments[3:], "/")
	} else {
		fallbackRef = segments[0]
		fallbackPath = strings.Join(segments[1:], "/")
	}

	cleanRef, err := ValidateRefName(fallbackRef)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateRepoPath(fallbackPath)
	if err != nil {
		return nil, err
	}
	return &ResolvedRefPath{
		Ref:  cleanRef,
		Path: cleanPath,
	}, nil
}

// ResolveRepoRefPath resolves a combined "<ref>/<path...>" tail against the repository's
// refs from Core GitData.ListRefs using longest-prefix matching.
func (s *Service) ResolveRepoRefPath(ctx context.Context, ownerSlug, name, refPath string) (*ResolvedRefPath, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, err
	}
	if _, err := ValidateRefPathTail(refPath); err != nil {
		return nil, err
	}
	coreTenant, coreRepo, _, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}

	var refs []RefEntry
	if s.gitData != nil {
		coreCtx := tenant.WithTenant(ctx, coreTenant)
		refsResp, listErr := s.gitData.ListRefs(coreCtx, &ListRefsRequest{
			TenantID: coreTenant,
			RepoID:   coreRepo,
		})
		if listErr != nil {
			return nil, listErr
		}
		if refsResp != nil {
			refs = refsResp.Refs
		}
	}

	return ResolveRefAndPath(refPath, refs)
}
