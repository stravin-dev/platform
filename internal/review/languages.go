package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// LanguageStatsConsumerName is the durable consumer name for push-triggered language stats recalculation.
	LanguageStatsConsumerName = "review-language-stats"

	maxLanguageTreeDepth           = 32
	maxLanguageTreeEntries         = 10_000
	maxLanguageBlobFetchBytes      = 512 << 10
	maxLanguageTotalBlobFetchBytes = 16 << 20
	defaultLanguageBackfillLimit   = 500
	maxLanguageBackfillBackoff     = 30 * time.Second
)

var skippedLanguageDirs = map[string]struct{}{
	".git":             {},
	"node_modules":     {},
	"vendor":           {},
	"dist":             {},
	"build":            {},
	"target":           {},
	".next":            {},
	".nuxt":            {},
	"__pycache__":      {},
	".venv":            {},
	"venv":             {},
	"third_party":      {},
	"bower_components": {},
	".yarn":            {},
	"coverage":         {},
}

var skippedLanguageFilenames = map[string]struct{}{
	"pnpm-lock.yaml":    {},
	"package-lock.json": {},
	"yarn.lock":         {},
	"cargo.lock":        {},
	"go.sum":            {},
	"poetry.lock":       {},
	"composer.lock":     {},
	"gemfile.lock":      {},
	"pipfile.lock":      {},
	"flake.lock":        {},
	"bun.lockb":         {},
	"uv.lock":           {},
}

var languageByExtension = map[string]string{
	".go":       "Go",
	".ts":       "TypeScript",
	".tsx":      "TypeScript",
	".mts":      "TypeScript",
	".cts":      "TypeScript",
	".js":       "JavaScript",
	".jsx":      "JavaScript",
	".mjs":      "JavaScript",
	".cjs":      "JavaScript",
	".py":       "Python",
	".pyi":      "Python",
	".rs":       "Rust",
	".md":       "Markdown",
	".markdown": "Markdown",
	".mdx":      "Markdown",
	".yml":      "YAML",
	".yaml":     "YAML",
	".sql":      "SQL",
	".css":      "CSS",
	".scss":     "CSS",
	".sass":     "CSS",
	".less":     "CSS",
	".html":     "HTML",
	".htm":      "HTML",
	".sh":       "Shell",
	".bash":     "Shell",
	".zsh":      "Shell",
	".fish":     "Shell",
	".json":     "JSON",
	".jsonc":    "JSON",
	".proto":    "Protobuf",
	".cue":      "CUE",
	".svg":      "SVG",
	".toml":     "TOML",
	".java":     "Java",
	".c":        "C",
	".h":        "C",
	".cc":       "C++",
	".cpp":      "C++",
	".cxx":      "C++",
	".hpp":      "C++",
	".hh":       "C++",
	".hxx":      "C++",
	".rb":       "Ruby",
	".swift":    "Swift",
	".kt":       "Kotlin",
	".kts":      "Kotlin",
	".tf":       "HCL",
	".tfvars":   "HCL",
	".hcl":      "HCL",
	".mk":       "Makefile",
	".xml":      "XML",
	".php":      "PHP",
	".cs":       "C#",
	".lua":      "Lua",
	".zig":      "Zig",
	".ex":       "Elixir",
	".exs":      "Elixir",
	".scala":    "Scala",
	".dart":     "Dart",
	".vue":      "Vue",
	".svelte":   "Svelte",
	".graphql":  "GraphQL",
	".gql":      "GraphQL",
	".nix":      "Nix",
}

// DetectLanguage maps a repository-relative file path to its canonical display language name.
// It returns ("", false) for skipped directories, lockfiles, minified bundles, and unrecognized extensions.
func DetectLanguage(filePath string) (string, bool) {
	clean := strings.TrimPrefix(path.Clean(strings.TrimSpace(filePath)), "/")
	if clean == "" || clean == "." {
		return "", false
	}
	if shouldSkipLanguagePath(clean) {
		return "", false
	}

	base := path.Base(clean)
	lowerBase := strings.ToLower(base)
	if _, skipped := skippedLanguageFilenames[lowerBase]; skipped {
		return "", false
	}
	if strings.HasSuffix(lowerBase, ".min.js") || strings.HasSuffix(lowerBase, ".min.css") {
		return "", false
	}

	if lowerBase == "dockerfile" || strings.HasPrefix(lowerBase, "dockerfile.") || strings.HasSuffix(lowerBase, ".dockerfile") {
		return "Dockerfile", true
	}
	if lowerBase == "makefile" || lowerBase == "gnumakefile" {
		return "Makefile", true
	}

	ext := strings.ToLower(path.Ext(lowerBase))
	if lang, ok := languageByExtension[ext]; ok {
		return lang, true
	}
	return "", false
}

func shouldSkipLanguagePath(cleanPath string) bool {
	for _, seg := range strings.Split(cleanPath, "/") {
		if _, skipped := skippedLanguageDirs[strings.ToLower(seg)]; skipped {
			return true
		}
	}
	return false
}

// ComputeRepoLanguages walks a repository tree in Stravin Core and accumulates byte counts per language.
// refOrOID may be a commit OID, branch name, full ref name, or empty string (resolves default branch).
func ComputeRepoLanguages(ctx context.Context, gitClient GitDataClient, coreTenantID, coreRepoID, refOrOID string) (map[string]int64, error) {
	if gitClient == nil {
		return nil, fmt.Errorf("%w: core gitdata client is not configured", ErrInvalidArgument)
	}
	coreTenantID = strings.TrimSpace(coreTenantID)
	coreRepoID = strings.TrimSpace(coreRepoID)
	if coreTenantID == "" || coreRepoID == "" {
		return nil, fmt.Errorf("%w: core_tenant_id and core_repo_id are required", ErrInvalidArgument)
	}

	coreCtx := tenant.WithTenant(ctx, coreTenantID)
	commitOID, err := resolveLanguageCommitOID(coreCtx, gitClient, coreTenantID, coreRepoID, refOrOID)
	if err != nil {
		return nil, err
	}
	if commitOID == "" || isZeroOID(commitOID) {
		return map[string]int64{}, nil
	}

	state := &languageWalkState{
		gitClient:    gitClient,
		coreTenantID: coreTenantID,
		coreRepoID:   coreRepoID,
		seenPaths:    make(map[string]struct{}),
		seenTrees:    make(map[string]struct{}),
		totals:       make(map[string]int64),
	}
	if err := state.walkTree(coreCtx, commitOID, "", "", 0); err != nil {
		return nil, err
	}
	return state.totals, nil
}

func resolveLanguageCommitOID(coreCtx context.Context, gitClient GitDataClient, coreTenantID, coreRepoID, refOrOID string) (string, error) {
	target := strings.TrimSpace(refOrOID)
	if isHexOID(target) {
		return target, nil
	}

	refsResp, err := gitClient.ListRefs(coreCtx, &ListRefsRequest{
		TenantID: coreTenantID,
		RepoID:   coreRepoID,
	})
	if err != nil {
		return "", fmt.Errorf("list refs for language stats (%s/%s): %w", coreTenantID, coreRepoID, err)
	}
	if refsResp == nil {
		return "", nil
	}

	if target != "" {
		normTarget := NormalizeBranch(target)
		for _, r := range refsResp.Refs {
			if r.Name == target || r.Name == "refs/heads/"+normTarget || r.ShortName == normTarget {
				return r.TargetOID, nil
			}
		}
	}
	if refsResp.HeadOID != "" {
		return refsResp.HeadOID, nil
	}
	defBranch := NormalizeBranch(refsResp.DefaultBranch)
	for _, r := range refsResp.Refs {
		if r.IsDefault || (defBranch != "" && r.ShortName == defBranch) {
			return r.TargetOID, nil
		}
	}
	return "", nil
}

type languageWalkState struct {
	gitClient        GitDataClient
	coreTenantID     string
	coreRepoID       string
	seenPaths        map[string]struct{}
	seenTrees        map[string]struct{}
	entryCount       int
	totalBlobFetched uint64
	totals           map[string]int64
}

func (w *languageWalkState) walkTree(coreCtx context.Context, commitOID, treeOID, prefix string, depth int) error {
	if depth > maxLanguageTreeDepth || w.entryCount >= maxLanguageTreeEntries {
		return nil
	}
	req := &ListTreeRequest{
		TenantID:  w.coreTenantID,
		RepoID:    w.coreRepoID,
		Recursive: true,
	}
	if treeOID != "" {
		req.TreeOID = treeOID
	} else {
		req.CommitOID = commitOID
		req.Path = prefix
	}

	resp, err := w.gitClient.ListTree(coreCtx, req)
	if err != nil {
		return fmt.Errorf("list tree for language stats (%s/%s): %w", w.coreTenantID, w.coreRepoID, err)
	}
	if resp == nil {
		return nil
	}

	type subtreeRef struct {
		path string
		oid  string
	}
	var subtrees []subtreeRef
	blobPrefixes := make(map[string]struct{})

	for _, entry := range resp.Entries {
		if w.entryCount >= maxLanguageTreeEntries {
			return nil
		}
		entryPath := joinTreeEntryPath(prefix, entry.Path, entry.Name)
		if entryPath == "" || shouldSkipLanguagePath(entryPath) {
			continue
		}

		entryType := strings.ToLower(strings.TrimSpace(entry.Type))
		switch entryType {
		case "tree", "dir":
			if entry.OID != "" {
				subtrees = append(subtrees, subtreeRef{path: entryPath, oid: entry.OID})
			}
		case "blob", "file", "":
			if _, dup := w.seenPaths[entryPath]; dup {
				continue
			}
			w.seenPaths[entryPath] = struct{}{}
			w.entryCount++

			if dir := path.Dir(entryPath); dir != "." {
				for d := dir; d != "." && d != "/"; d = path.Dir(d) {
					blobPrefixes[d] = struct{}{}
				}
			}

			lang, ok := DetectLanguage(entryPath)
			if !ok {
				continue
			}
			size := w.resolveEntrySize(coreCtx, entry)
			if size > 0 {
				w.totals[lang] += size
			}
		}
	}

	for _, st := range subtrees {
		if w.entryCount >= maxLanguageTreeEntries {
			break
		}
		if _, alreadyExpanded := blobPrefixes[st.path]; alreadyExpanded {
			continue
		}
		treeKey := st.oid + "\x00" + st.path
		if _, visited := w.seenTrees[treeKey]; visited {
			continue
		}
		w.seenTrees[treeKey] = struct{}{}
		if err := w.walkTree(coreCtx, commitOID, st.oid, st.path, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *languageWalkState) resolveEntrySize(coreCtx context.Context, entry TreeEntry) int64 {
	if entry.SizeBytes > 0 {
		return int64(entry.SizeBytes) //nolint:gosec // git blob sizes fit safely in int64
	}
	if entry.OID == "" || w.totalBlobFetched >= maxLanguageTotalBlobFetchBytes {
		return 0
	}
	data, err := w.gitClient.GetBlob(coreCtx, &GetBlobRequest{
		TenantID: w.coreTenantID,
		RepoID:   w.coreRepoID,
		BlobOID:  entry.OID,
		MaxBytes: maxLanguageBlobFetchBytes,
	})
	if err != nil || len(data) == 0 {
		return 0
	}
	w.totalBlobFetched += uint64(len(data))
	return int64(len(data))
}

func joinTreeEntryPath(prefix, entryPath, name string) string {
	p := strings.TrimSpace(entryPath)
	if p == "" {
		if prefix != "" {
			p = path.Join(prefix, strings.TrimSpace(name))
		} else {
			p = strings.TrimSpace(name)
		}
	} else if prefix != "" && !strings.HasPrefix(p, prefix+"/") && p != prefix {
		p = path.Join(prefix, p)
	}
	clean := strings.TrimPrefix(path.Clean(p), "/")
	if clean == "." || clean == "" || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func isZeroOID(oid string) bool {
	trimmed := strings.TrimSpace(oid)
	if trimmed == "" {
		return true
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != '0' {
			return false
		}
	}
	return true
}

// UpdateRepositoryLanguages updates only languages_json and updated_at for a catalog repository.
func (s *Service) UpdateRepositoryLanguages(ctx context.Context, tenantID, repoID string, languages map[string]int64) error {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		var err error
		tid, err = tenant.FromContext(ctx)
		if err != nil {
			return err
		}
	} else if ctxTenant, err := tenant.FromContext(ctx); err == nil && !tenant.Match(ctxTenant, tid) {
		return ErrTenantMismatch
	}
	if strings.TrimSpace(repoID) == "" {
		return fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	return s.store.UpdateRepositoryLanguages(tenant.WithTenant(ctx, tid), tid, strings.TrimSpace(repoID), languages, s.now())
}

// BackfillLanguages computes and persists language statistics for catalog repositories with empty languages_json.
func (s *Service) BackfillLanguages(ctx context.Context, logger *slog.Logger) error {
	if s.gitData == nil {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}

	repos, err := s.store.ListRepositoriesNeedingLanguageBackfill(ctx, defaultLanguageBackfillLimit)
	if err != nil {
		return err
	}

	var firstErr error
	updated := 0
	for _, repo := range repos {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		coreTenant, coreRepo := repo.CoreKeys()
		langs, calcErr := ComputeRepoLanguages(ctx, s.gitData, coreTenant, coreRepo, repo.DefaultBranch)
		if calcErr != nil {
			logger.WarnContext(ctx, "language backfill failed for repository",
				"tenant_id", repo.TenantID, "repo", repo.FullName, "err", calcErr)
			if firstErr == nil {
				firstErr = calcErr
			}
			continue
		}
		if len(langs) == 0 {
			continue
		}
		if saveErr := s.UpdateRepositoryLanguages(tenant.WithTenant(ctx, repo.TenantID), repo.TenantID, repo.ID, langs); saveErr != nil {
			logger.WarnContext(ctx, "language backfill persist failed for repository",
				"tenant_id", repo.TenantID, "repo", repo.FullName, "err", saveErr)
			if firstErr == nil {
				firstErr = saveErr
			}
			continue
		}
		updated++
	}
	if updated > 0 {
		logger.InfoContext(ctx, "backfilled repository language statistics", "updated_count", updated)
	}
	return firstErr
}

// BackfillLanguagesWithRetry runs BackfillLanguages with bounded exponential backoff on transient startup errors.
func (s *Service) BackfillLanguagesWithRetry(ctx context.Context, logger *slog.Logger, maxAttempts int, initialBackoff time.Duration) {
	if s.gitData == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	if initialBackoff <= 0 {
		initialBackoff = time.Second
	}

	backoff := initialBackoff
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return
		}
		err := s.BackfillLanguages(ctx, logger)
		if err == nil {
			return
		}
		if attempt == maxAttempts {
			logger.WarnContext(ctx, "repository language backfill finished with remaining errors", "attempts", attempt, "err", err)
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxLanguageBackfillBackoff {
			backoff = maxLanguageBackfillBackoff
		}
	}
}

// LanguageStatsConsumer subscribes to STRAVIN_CORE ref.updated events and recalculates repository
// language statistics whenever a repository's default branch advances.
type LanguageStatsConsumer struct {
	svc    *Service
	logger *slog.Logger
}

// NewLanguageStatsConsumer constructs a push-triggered language stats consumer backed by svc.
func NewLanguageStatsConsumer(svc *Service, logger *slog.Logger) *LanguageStatsConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &LanguageStatsConsumer{svc: svc, logger: logger}
}

// HandleMessage parses a STRAVIN_CORE ref.updated event and recalculates languages_json if the default branch changed.
func (c *LanguageStatsConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	env, err := parseCoreRefUpdatedEnvelope(subject, raw)
	if err != nil {
		return err
	}
	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}
	if isZeroOID(env.Data.OID) || c.svc == nil || c.svc.gitData == nil {
		return nil
	}

	pushedRef := strings.TrimSpace(env.Data.Ref)
	if strings.HasPrefix(pushedRef, "refs/") && !strings.HasPrefix(pushedRef, "refs/heads/") {
		return nil
	}

	repo, err := c.resolveCatalogRepo(ctx, env.TenantID, env.RepoID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	defaultBranch := NormalizeBranch(repo.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if NormalizeBranch(pushedRef) != defaultBranch {
		return nil
	}

	coreTenant, coreRepo := repo.CoreKeys()
	langs, err := ComputeRepoLanguages(ctx, c.svc.gitData, coreTenant, coreRepo, env.Data.OID)
	if err != nil {
		return fmt.Errorf("compute language stats for %s: %w", repo.FullName, err)
	}
	if err := c.svc.UpdateRepositoryLanguages(tenant.WithTenant(ctx, repo.TenantID), repo.TenantID, repo.ID, langs); err != nil {
		return fmt.Errorf("persist language stats for %s: %w", repo.FullName, err)
	}
	return nil
}

func (c *LanguageStatsConsumer) resolveCatalogRepo(ctx context.Context, coreTenantID, coreRepoID string) (*Repository, error) {
	repo, err := c.svc.GetRepositoryByCoreKeys(tenant.WithTenant(ctx, coreTenantID), coreTenantID, coreRepoID)
	if err == nil {
		return repo, nil
	}
	if !errors.Is(err, ErrNotFound) || coreTenantID == "default" {
		return nil, err
	}
	return c.svc.GetRepositoryByCoreKeys(tenant.WithTenant(ctx, "default"), coreTenantID, coreRepoID)
}

func (c *LanguageStatsConsumer) processJetStreamMsg(ctx context.Context, msg jetstream.Msg) {
	msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
	msgCtx, span := otel.Tracer("stravin-review").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
		if isPermanentEventError(handleErr) {
			c.logger.ErrorContext(msgCtx, "terminating invalid core ref.updated message for language stats", "subject", msg.Subject(), "err", handleErr)
			telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "term")
			_ = msg.Term()
			return
		}
		c.logger.ErrorContext(msgCtx, "failed to recalculate repository language stats", "subject", msg.Subject(), "err", handleErr)
		telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "nak")
		_ = msg.NakWithDelay(events.DefaultNakDelay)
		return
	}
	telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "ack")
	_ = msg.Ack()
}

// StartJetStream binds the durable review-language-stats consumer on STRAVIN_CORE and consumes until ctx is cancelled.
func (c *LanguageStatsConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamCore, jetstream.ConsumerConfig{
		Durable:       LanguageStatsConsumerName,
		FilterSubject: CoreRefFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    events.DefaultConsumerMaxDeliver,
		BackOff:       events.DefaultConsumerBackOff(),
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", LanguageStatsConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		c.processJetStreamMsg(ctx, msg)
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", LanguageStatsConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}
