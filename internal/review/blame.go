package review

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"stravin.dev/platform/pkg/tenant"
)

const (
	// MaxBlameCommits caps how many path-touching commits are walked when computing file blame.
	MaxBlameCommits uint32 = 100
)

var (
	rePRNumberInCommit = regexp.MustCompile(`(?:\(#(\d+)\)|Merge pull request #(\d+))`)
	reSafeUsernameSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

const stravinNoreplyEmailSuffix = "@users.noreply.stravin.local"

// BlamePullRequest summarizes an associated pull request for a blame commit.
type BlamePullRequest struct {
	Number int64   `json:"number"`
	Title  string  `json:"title"`
	State  PRState `json:"state"`
}

// BlameCommit holds commit metadata for a blame hunk.
type BlameCommit struct {
	SHA             string            `json:"sha"`
	ShortSHA        string            `json:"short_sha"`
	Subject         string            `json:"subject"`
	Message         string            `json:"message"`
	AuthorName      string            `json:"author_name"`
	AuthorEmail     string            `json:"author_email"`
	AuthorUsername  string            `json:"author_username,omitempty"`
	AuthorAvatarURL string            `json:"author_avatar_url,omitempty"`
	CommittedAt     string            `json:"committed_at"`
	Additions       *int              `json:"additions,omitempty"`
	Deletions       *int              `json:"deletions,omitempty"`
	PR              *BlamePullRequest `json:"pr,omitempty"`
}

// BlameHunk represents a contiguous 1-indexed inclusive range of lines attributed to one commit.
type BlameHunk struct {
	StartLine int         `json:"start_line"`
	EndLine   int         `json:"end_line"`
	Commit    BlameCommit `json:"commit"`
}

// RepoBlameResponse is returned by GET /v1/catalog/repos/{org}/{repo}/blame.
type RepoBlameResponse struct {
	Ref       string      `json:"ref"`
	Path      string      `json:"path"`
	IsBinary  bool        `json:"is_binary,omitempty"`
	LineCount int         `json:"line_count"`
	Hunks     []BlameHunk `json:"hunks"`
}

type trackedBlameLine struct {
	origIdx int
	curLine int
}

type commitDiffStats struct {
	additions int
	deletions int
}

// GetRepoBlame computes contiguous line-by-line blame hunks for (ownerSlug, name, ref, repoPath),
// enriched with commit metadata, diff stats when available, and associated pull request info.
func (s *Service) GetRepoBlame(ctx context.Context, ownerSlug, name, ref, repoPath string) (*RepoBlameResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	cleanRef, err := ValidateRefName(ref)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	if cleanPath == "" {
		return nil, fmt.Errorf("%w: blame path is required", ErrInvalidArgument)
	}
	coreTenant, coreRepo, defaultBranch, err := s.resolveCoreRepoKeyAndBranch(ctx, ownerSlug, name)
	if err != nil {
		return nil, err
	}
	if cleanRef == "" {
		cleanRef = defaultBranch
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	blobMeta, _, err := s.GetRepoBlob(ctx, ownerSlug, name, cleanRef, cleanPath, DefaultBlobPreviewMaxBytes)
	if err != nil {
		return nil, err
	}
	if blobMeta.IsBinary {
		return &RepoBlameResponse{
			Ref:       cleanRef,
			Path:      cleanPath,
			IsBinary:  true,
			LineCount: 0,
			Hunks:     []BlameHunk{},
		}, nil
	}

	numLines := countBlameLines(blobMeta.Content)
	if numLines == 0 {
		return &RepoBlameResponse{
			Ref:       cleanRef,
			Path:      cleanPath,
			LineCount: 0,
			Hunks:     []BlameHunk{},
		}, nil
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	logResp, err := s.gitData.GetCommitLog(coreCtx, &GetCommitLogRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Ref:      cleanRef,
		Path:     cleanPath,
		Limit:    MaxBlameCommits,
	})
	if err != nil {
		return nil, err
	}
	if logResp == nil || len(logResp.Commits) == 0 {
		return &RepoBlameResponse{
			Ref:       cleanRef,
			Path:      cleanPath,
			LineCount: numLines,
			Hunks:     []BlameHunk{},
		}, nil
	}

	commits := logResp.Commits
	lineCommit := make([]int, numLines)
	for i := range lineCommit {
		lineCommit[i] = -1
	}

	active := make([]trackedBlameLine, numLines)
	for i := 0; i < numLines; i++ {
		active[i] = trackedBlameLine{origIdx: i, curLine: i + 1}
	}

	statsByCommit := make(map[int]commitDiffStats)
	currentPath := cleanPath

	for i := range commits {
		if len(active) == 0 {
			break
		}
		c := &commits[i]
		isOldest := len(c.ParentOIDs) == 0 || i == len(commits)-1
		if isOldest {
			for _, tl := range active {
				lineCommit[tl.origIdx] = i
			}
			break
		}

		diffResp, diffErr := s.gitData.GetDiff(coreCtx, &GetDiffRequest{
			TenantID: coreTenant,
			RepoID:   coreRepo,
			BaseOID:  c.ParentOIDs[0],
			HeadOID:  c.OID,
		})
		if diffErr != nil || diffResp == nil || len(diffResp.Files) == 0 {
			continue
		}

		var totalAdd, totalDel int
		var matchedFile *DiffFileEntry
		for fi := range diffResp.Files {
			f := &diffResp.Files[fi]
			totalAdd += int(f.Additions)
			totalDel += int(f.Deletions)
			if f.Path == currentPath {
				matchedFile = f
			}
		}
		statsByCommit[i] = commitDiffStats{additions: totalAdd, deletions: totalDel}

		if matchedFile == nil {
			continue
		}
		if len(matchedFile.Hunks) == 0 && matchedFile.ChangeKind == "added" {
			for _, tl := range active {
				lineCommit[tl.origIdx] = i
			}
			break
		}

		assigned, remaining := applyBlameDiffFile(active, matchedFile)
		for _, origIdx := range assigned {
			lineCommit[origIdx] = i
		}
		active = remaining
		if matchedFile.OldPath != "" && matchedFile.OldPath != currentPath {
			currentPath = matchedFile.OldPath
		}
	}

	fallbackIdx := len(commits) - 1
	for i := range lineCommit {
		if lineCommit[i] < 0 {
			lineCommit[i] = fallbackIdx
		}
	}

	prIndex := s.buildRepoPRIndex(ctx, tenantID, ownerSlug, name, coreRepo)

	// Resolve any usr_<uuid> author names via stravin-auth if present.
	principalIDs := make([]string, 0)
	for i := range commits {
		if isPrincipalID(commits[i].AuthorName) {
			principalIDs = append(principalIDs, commits[i].AuthorName)
		}
	}
	resolvedUsers := s.resolveUsernames(ctx, tenantID, principalIDs)

	commitCache := make(map[int]BlameCommit)
	getCommit := func(idx int) BlameCommit {
		if cached, ok := commitCache[idx]; ok {
			return cached
		}
		c := &commits[idx]
		bc := buildBlameCommit(c, statsByCommit, idx, prIndex, resolvedUsers)
		commitCache[idx] = bc
		return bc
	}

	hunks := make([]BlameHunk, 0)
	start := 0
	for i := 1; i <= numLines; i++ {
		if i == numLines || lineCommit[i] != lineCommit[start] {
			hunks = append(hunks, BlameHunk{
				StartLine: start + 1,
				EndLine:   i,
				Commit:    getCommit(lineCommit[start]),
			})
			start = i
		}
	}

	return &RepoBlameResponse{
		Ref:       cleanRef,
		Path:      cleanPath,
		LineCount: numLines,
		Hunks:     hunks,
	}, nil
}

func countBlameLines(content string) int {
	if content == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(content, "\n")
	if trimmed == "" {
		return 1
	}
	return strings.Count(trimmed, "\n") + 1
}

// applyBlameDiffFile maps active tracked lines backward across a single commit's diff file hunks.
// Lines introduced in this file diff are returned in assigned (as original 0-based indices);
// surviving lines are returned in remaining with updated 1-based line numbers in the parent commit.
func applyBlameDiffFile(active []trackedBlameLine, file *DiffFileEntry) (assigned []int, remaining []trackedBlameLine) {
	if file == nil || len(file.Hunks) == 0 {
		return nil, active
	}

	hunks := append([]DiffHunk(nil), file.Hunks...)
	sort.Slice(hunks, func(i, j int) bool {
		return hunks[i].NewStart < hunks[j].NewStart
	})

	addedLines := make(map[int]struct{})
	contextMap := make(map[int]int)
	for _, h := range hunks {
		for _, dl := range h.Lines {
			kind := strings.ToLower(strings.TrimSpace(dl.Kind))
			switch kind {
			case "add", "+":
				if dl.NewLine > 0 {
					addedLines[int(dl.NewLine)] = struct{}{}
				}
			case "context", "":
				if dl.NewLine > 0 && dl.OldLine > 0 {
					contextMap[int(dl.NewLine)] = int(dl.OldLine)
				}
			}
		}
	}

	remaining = make([]trackedBlameLine, 0, len(active))
	for _, tl := range active {
		if _, isAdded := addedLines[tl.curLine]; isAdded {
			assigned = append(assigned, tl.origIdx)
			continue
		}
		if oldLine, ok := contextMap[tl.curLine]; ok {
			remaining = append(remaining, trackedBlameLine{origIdx: tl.origIdx, curLine: oldLine})
			continue
		}

		// Compute cumulative shift from hunks completely preceding tl.curLine.
		delta := 0
		insideUnlistedHunk := false
		for _, h := range hunks {
			newStart := int(h.NewStart)
			newLines := int(h.NewLines)
			oldLines := int(h.OldLines)

			if newLines == 0 {
				// Pure deletion after newStart (or at start of file when newStart == 0).
				if tl.curLine > newStart {
					delta += oldLines
				}
				continue
			}

			newEnd := newStart + newLines - 1
			if tl.curLine > newEnd {
				delta += oldLines - newLines
			} else if tl.curLine >= newStart && tl.curLine <= newEnd {
				// Line sits inside a hunk that provided no per-line breakdown; attribute to this commit.
				insideUnlistedHunk = true
				break
			}
		}

		if insideUnlistedHunk {
			assigned = append(assigned, tl.origIdx)
			continue
		}

		mapped := tl.curLine + delta
		if mapped < 1 {
			mapped = 1
		}
		remaining = append(remaining, trackedBlameLine{origIdx: tl.origIdx, curLine: mapped})
	}
	return assigned, remaining
}

type repoPRIndex struct {
	byMergeSHA map[string]*BlamePullRequest
	byHeadSHA  map[string]*BlamePullRequest
	byNumber   map[int64]*BlamePullRequest
}

func (s *Service) buildRepoPRIndex(ctx context.Context, tenantID, ownerSlug, repoName, coreRepo string) *repoPRIndex {
	idx := &repoPRIndex{
		byMergeSHA: make(map[string]*BlamePullRequest),
		byHeadSHA:  make(map[string]*BlamePullRequest),
		byNumber:   make(map[int64]*BlamePullRequest),
	}
	if s.store == nil {
		return idx
	}

	candidates := make([]string, 0, 3)
	addCandidate := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, existing := range candidates {
			if existing == v {
				return
			}
		}
		candidates = append(candidates, v)
	}
	addCandidate(repoName)
	addCandidate(ownerSlug + "/" + repoName)
	addCandidate(coreRepo)

	for _, repoID := range candidates {
		prs, err := s.store.ListPullRequests(ctx, tenantID, ListPRFilter{RepoID: repoID, Limit: 500})
		if err != nil {
			continue
		}
		for _, pr := range prs {
			if pr == nil {
				continue
			}
			summary := &BlamePullRequest{
				Number: pr.Number,
				Title:  pr.Title,
				State:  pr.State,
			}
			if sha := strings.ToLower(strings.TrimSpace(pr.MergeCommitOID)); sha != "" {
				if _, exists := idx.byMergeSHA[sha]; !exists {
					idx.byMergeSHA[sha] = summary
				}
			}
			if sha := strings.ToLower(strings.TrimSpace(pr.HeadCommitOID)); sha != "" {
				if _, exists := idx.byHeadSHA[sha]; !exists {
					idx.byHeadSHA[sha] = summary
				}
			}
			if pr.Number > 0 {
				if _, exists := idx.byNumber[pr.Number]; !exists {
					idx.byNumber[pr.Number] = summary
				}
			}
		}
	}
	return idx
}

func (idx *repoPRIndex) matchCommit(sha, message string) *BlamePullRequest {
	if idx == nil {
		return nil
	}
	lowerSHA := strings.ToLower(strings.TrimSpace(sha))
	if lowerSHA != "" {
		if pr, ok := idx.byMergeSHA[lowerSHA]; ok {
			return pr
		}
		if pr, ok := idx.byHeadSHA[lowerSHA]; ok {
			return pr
		}
	}
	if matches := rePRNumberInCommit.FindStringSubmatch(message); len(matches) >= 3 {
		numStr := matches[1]
		if numStr == "" {
			numStr = matches[2]
		}
		if n, err := strconv.ParseInt(numStr, 10, 64); err == nil && n > 0 {
			if pr, ok := idx.byNumber[n]; ok {
				return pr
			}
		}
	}
	return nil
}

func buildBlameCommit(
	c *CommitEntry,
	statsByCommit map[int]commitDiffStats,
	idx int,
	prIndex *repoPRIndex,
	resolvedUsers map[string]string,
) BlameCommit {
	shortSHA := strings.TrimSpace(c.ShortOID)
	if shortSHA == "" && len(c.OID) >= 7 {
		shortSHA = c.OID[:7]
	}
	subject := strings.TrimSpace(c.Subject)
	body := strings.TrimSpace(c.Body)
	message := subject
	if body != "" {
		if message != "" {
			message = message + "\n\n" + body
		} else {
			message = body
		}
	}
	committedAt := strings.TrimSpace(c.CommitterTime)
	if committedAt == "" {
		committedAt = strings.TrimSpace(c.AuthorTime)
	}

	username := ""
	if resolved := resolvedUsers[strings.TrimSpace(c.AuthorName)]; resolved != "" {
		username = resolved
	} else if email := strings.TrimSpace(c.AuthorEmail); strings.HasSuffix(strings.ToLower(email), stravinNoreplyEmailSuffix) {
		localPart := email[:len(email)-len(stravinNoreplyEmailSuffix)]
		if reSafeUsernameSlug.MatchString(localPart) {
			username = localPart
		}
	}

	bc := BlameCommit{
		SHA:            c.OID,
		ShortSHA:       shortSHA,
		Subject:        subject,
		Message:        message,
		AuthorName:     c.AuthorName,
		AuthorEmail:    c.AuthorEmail,
		AuthorUsername: username,
		CommittedAt:    committedAt,
		PR:             prIndex.matchCommit(c.OID, message),
	}
	if st, ok := statsByCommit[idx]; ok {
		add := st.additions
		del := st.deletions
		bc.Additions = &add
		bc.Deletions = &del
	}
	return bc
}
