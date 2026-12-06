package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

const (
	// StreamCore is the NATS JetStream stream emitted by stravin-core's stravin-relay.
	StreamCore = "STRAVIN_CORE"

	// CoreRefConsumerName is the durable consumer name for stravin-run's push-event trigger.
	CoreRefConsumerName = "run-core-refs"
	// CoreRefFilterSubj filters STRAVIN_CORE ref-update events across tenants and repos.
	CoreRefFilterSubj = "stravin.core.*.*.ref.updated"
)

// RepoMetadata maps between Stravin catalog identity (tenant_id, org/repo) and immutable Core keys.
type RepoMetadata struct {
	TenantID      string
	FullName      string
	CoreTenantID  string
	CoreRepoID    string
	DefaultBranch string
}

// RepoResolver resolves repository metadata between Stravin Core keys and catalog full names.
type RepoResolver interface {
	ResolveByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (RepoMetadata, error)
	ResolveByFullName(ctx context.Context, tenantID, fullName string) (RepoMetadata, error)
}

// HTTPReviewRepoResolver resolves repository metadata against stravin-review's catalog HTTP API.
type HTTPReviewRepoResolver struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPReviewRepoResolver constructs an HTTPReviewRepoResolver targeting baseURL.
func NewHTTPReviewRepoResolver(baseURL string, client *http.Client) *HTTPReviewRepoResolver {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPReviewRepoResolver{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Client:  client,
	}
}

type reviewCatalogRepoDTO struct {
	TenantID      string `json:"tenant_id"`
	OwnerSlug     string `json:"owner_slug"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	CoreTenantID  string `json:"core_tenant_id"`
	CoreRepoID    string `json:"core_repo_id"`
	DefaultBranch string `json:"default_branch"`
}

func (d reviewCatalogRepoDTO) toMetadata(fallbackTenant, fallbackCoreTenant, fallbackCoreRepo string) RepoMetadata {
	tid := strings.TrimSpace(d.TenantID)
	if tid == "" {
		tid = fallbackTenant
	}
	fullName := strings.TrimSpace(d.FullName)
	if fullName == "" && d.OwnerSlug != "" && d.Name != "" {
		fullName = d.OwnerSlug + "/" + d.Name
	}
	ct := strings.TrimSpace(d.CoreTenantID)
	cr := strings.TrimSpace(d.CoreRepoID)
	if ct == "" {
		if d.OwnerSlug != "" {
			ct = d.OwnerSlug
		} else {
			ct = fallbackCoreTenant
		}
	}
	if cr == "" {
		if d.Name != "" {
			cr = d.Name
		} else {
			cr = fallbackCoreRepo
		}
	}
	defBranch := strings.TrimSpace(d.DefaultBranch)
	if defBranch == "" {
		defBranch = "main"
	}
	return RepoMetadata{
		TenantID:      tid,
		FullName:      fullName,
		CoreTenantID:  ct,
		CoreRepoID:    cr,
		DefaultBranch: defBranch,
	}
}

// ResolveByCoreKeys looks up a catalog repository by its immutable Core (core_tenant_id, core_repo_id).
func (r *HTTPReviewRepoResolver) ResolveByCoreKeys(ctx context.Context, coreTenantID, coreRepoID string) (RepoMetadata, error) {
	if r == nil || r.BaseURL == "" {
		return RepoMetadata{}, ErrNotFound
	}
	tenantsToTry := []string{coreTenantID}
	if coreTenantID != "default" {
		tenantsToTry = append(tenantsToTry, "default")
	}
	q := url.Values{}
	q.Set("core_tenant_id", coreTenantID)
	q.Set("core_repo_id", coreRepoID)
	endpoint := r.BaseURL + "/v1/catalog/repos/by-core?" + q.Encode()

	for _, tid := range tenantsToTry {
		dto, err := r.fetchRepo(ctx, tid, endpoint)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return RepoMetadata{}, err
		}
		return dto.toMetadata(tid, coreTenantID, coreRepoID), nil
	}
	return RepoMetadata{}, ErrNotFound
}

// ResolveByFullName looks up a catalog repository by its catalog full_name (org/repo).
func (r *HTTPReviewRepoResolver) ResolveByFullName(ctx context.Context, tenantID, fullName string) (RepoMetadata, error) {
	if r == nil || r.BaseURL == "" {
		return RepoMetadata{}, ErrNotFound
	}
	idx := strings.LastIndex(strings.TrimSpace(fullName), "/")
	if idx <= 0 || idx == len(strings.TrimSpace(fullName))-1 {
		return RepoMetadata{}, ErrNotFound
	}
	trimmed := strings.TrimSpace(fullName)
	orgPath := trimmed[:idx]
	repoSlug := trimmed[idx+1:]
	endpoint := r.BaseURL + "/v1/catalog/repos/" + url.PathEscape(orgPath) + "/" + url.PathEscape(repoSlug)
	dto, err := r.fetchRepo(ctx, tenantID, endpoint)
	if err != nil {
		return RepoMetadata{}, err
	}
	return dto.toMetadata(tenantID, orgPath, repoSlug), nil
}

func (r *HTTPReviewRepoResolver) fetchRepo(ctx context.Context, tenantID, endpoint string) (reviewCatalogRepoDTO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return reviewCatalogRepoDTO{}, err
	}
	req.Header.Set(tenant.HeaderName, tenantID)
	resp, err := r.Client.Do(req) //#nosec G704 -- trusted internal stravin-review base URL
	if err != nil {
		return reviewCatalogRepoDTO{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return reviewCatalogRepoDTO{}, ErrNotFound
	}
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return reviewCatalogRepoDTO{}, fmt.Errorf("review catalog lookup returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dto reviewCatalogRepoDTO
	if err := json.NewDecoder(resp.Body).Decode(&dto); err != nil {
		return reviewCatalogRepoDTO{}, fmt.Errorf("decode review catalog repo: %w", err)
	}
	return dto, nil
}

// WorkflowTreeEntry represents a file or directory entry returned by Core GitData.ListTree.
type WorkflowTreeEntry struct {
	Name string
	Type string
	OID  string
}

// GitWorkflowFetcher reads .stravin/workflows directory trees and blobs from Stravin Core GitData.
type GitWorkflowFetcher interface {
	ListWorkflowTree(ctx context.Context, coreTenantID, coreRepoID, commitOID, dirPath string) (treeOID string, entries []WorkflowTreeEntry, err error)
	GetBlob(ctx context.Context, coreTenantID, coreRepoID, blobOID string, maxBytes uint64) ([]byte, error)
}

// CommitMetadata holds commit display fields returned by Core GitData.
type CommitMetadata struct {
	Message     string
	AuthorName  string
	AuthorEmail string
}

// GitCommitFetcher optionally retrieves commit metadata for workflow run display enrichment.
type GitCommitFetcher interface {
	GetCommit(ctx context.Context, coreTenantID, coreRepoID, commitOID string) (CommitMetadata, error)
}

const maxCommitTitleRunes = 200

// CoreRefUpdatedEnvelope matches the STRAVIN_CORE ref.updated contract emitted by stravin-relay.
type CoreRefUpdatedEnvelope struct {
	EventID        string            `json:"event_id"`
	EventType      string            `json:"event_type"`
	SchemaVersion  string            `json:"schema_version"`
	OccurredAt     time.Time         `json:"occurred_at"`
	TenantID       string            `json:"tenant_id"`
	RepoID         string            `json:"repo_id"`
	Traceparent    string            `json:"traceparent,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Data           CoreRefUpdateData `json:"data"`
	Payload        json.RawMessage   `json:"payload,omitempty"`
}

// CoreRefUpdateData holds ref advancement fields emitted by stravin-relay.
type CoreRefUpdateData struct {
	Ref          string `json:"ref"`
	RefName      string `json:"ref_name,omitempty"`
	OID          string `json:"oid"`
	NewOID       string `json:"new_oid,omitempty"`
	PrevOID      string `json:"prev_oid"`
	OldOID       string `json:"old_oid,omitempty"`
	PackID       string `json:"pack_id"`
	ULID         string `json:"ulid"`
	Epoch        uint64 `json:"epoch"`
	ActorID      string `json:"actor_id"`
	ObjectFormat string `json:"object_format"`
	OriginRegion string `json:"origin_region,omitempty"`
	IsForcePush  bool   `json:"is_force_push"`
}

func (d *CoreRefUpdateData) normalize() {
	if d.Ref == "" && d.RefName != "" {
		d.Ref = d.RefName
	}
	if d.OID == "" && d.NewOID != "" {
		d.OID = d.NewOID
	}
	if d.PrevOID == "" && d.OldOID != "" {
		d.PrevOID = d.OldOID
	}
}

// CoreRefConsumer processes STRAVIN_CORE ref.updated events and auto-triggers matching push workflows.
type CoreRefConsumer struct {
	svc      *Service
	git      GitWorkflowFetcher
	repos    RepoResolver
	compiler *workflow.Compiler
	logger   *slog.Logger

	dedupMu sync.Mutex
	seen    map[string]struct{}
}

// NewCoreRefConsumer constructs a push-event workflow trigger consumer.
func NewCoreRefConsumer(svc *Service, git GitWorkflowFetcher, repos RepoResolver, logger *slog.Logger) *CoreRefConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &CoreRefConsumer{
		svc:      svc,
		git:      git,
		repos:    repos,
		compiler: workflow.NewCompiler(workflow.Options{}),
		logger:   logger,
		seen:     make(map[string]struct{}),
	}
}

// HandleMessage parses a STRAVIN_CORE ref.updated message, discovers matching .stravin/workflows/* files,
// and idempotently triggers a workflow run for each matching push workflow.
func (c *CoreRefConsumer) HandleMessage(ctx context.Context, subject string, raw []byte) error {
	env, err := parseCoreRefEnvelope(subject, raw)
	if err != nil {
		return err
	}
	if env.Traceparent != "" {
		carrier := propagation.MapCarrier{"traceparent": env.Traceparent}
		ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	}

	// Only trigger push workflows on branch updates (refs/heads/*) that are not branch deletions.
	if !strings.HasPrefix(env.Data.Ref, "refs/heads/") || isZeroOID(env.Data.OID) {
		return nil
	}
	if c.git == nil {
		return nil
	}

	branchName := strings.TrimPrefix(env.Data.Ref, "refs/heads/")
	coreTenant := env.TenantID
	coreRepo := env.RepoID

	meta, err := c.resolveRepo(ctx, coreTenant, coreRepo)
	if err != nil {
		return err
	}

	treeOID, entries, err := c.git.ListWorkflowTree(ctx, meta.CoreTenantID, meta.CoreRepoID, env.Data.OID, workflow.WorkflowsDir)
	if err != nil {
		if isGitTreeNotFound(err) {
			return nil
		}
		return fmt.Errorf("list %s at %s: %w", workflow.WorkflowsDir, env.Data.OID, err)
	}
	if len(entries) == 0 {
		return nil
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	var commitTitle, actorName string
	if cf, ok := c.git.(GitCommitFetcher); ok {
		cm, cmErr := cf.GetCommit(ctx, meta.CoreTenantID, meta.CoreRepoID, env.Data.OID)
		if cmErr != nil {
			c.logger.WarnContext(ctx, "failed to fetch commit metadata for push trigger",
				"repo_id", meta.FullName, "commit_oid", env.Data.OID, "err", cmErr)
		} else {
			commitTitle = extractCommitTitle(cm.Message, maxCommitTitleRunes)
			actorName = extractActorName(cm.AuthorName, cm.AuthorEmail)
		}
	}

	runCtx := tenant.WithTenant(ctx, meta.TenantID)
	for _, entry := range entries {
		if entry.Type != "" && entry.Type != "blob" {
			continue
		}
		ext := strings.ToLower(path.Ext(entry.Name))
		if ext != ".yml" && ext != ".yaml" && ext != ".cue" {
			continue
		}
		wfPath := path.Join(workflow.WorkflowsDir, entry.Name)

		blob, blobErr := c.git.GetBlob(ctx, meta.CoreTenantID, meta.CoreRepoID, entry.OID, uint64(workflow.MaxRawWorkflowBytes))
		if blobErr != nil {
			return fmt.Errorf("get workflow blob %s (%s): %w", wfPath, entry.OID, blobErr)
		}

		ir, compErr := c.compiler.CompileBytes(ctx, wfPath, blob, nil)
		if compErr != nil {
			c.logger.WarnContext(ctx, "skipping invalid workflow on push",
				"repo_id", meta.FullName, "workflow_path", wfPath, "commit_oid", env.Data.OID, "err", compErr)
			continue
		}

		if !matchesPushTrigger(ir.Triggers, branchName) {
			continue
		}

		alreadyExists, dedupErr := c.alreadyTriggered(runCtx, meta.TenantID, meta.FullName, wfPath, env.Data.OID)
		if dedupErr != nil {
			return dedupErr
		}
		if alreadyExists {
			continue
		}

		_, _, createErr := c.svc.CreateWorkflowRun(runCtx, CreateRunInput{
			RepoID:            meta.FullName,
			CoreTenantID:      meta.CoreTenantID,
			CoreRepoID:        meta.CoreRepoID,
			WorkflowPath:      wfPath,
			WorkflowSource:    WorkflowSourceTargetBranch,
			WorkflowSourceOID: env.Data.OID,
			TriggerEvent:      "push",
			RefName:           env.Data.Ref,
			DefaultRefName:    "refs/heads/" + meta.DefaultBranch,
			CommitOID:         env.Data.OID,
			TreeOID:           treeOID,
			ActorID:           env.Data.ActorID,
			CommitTitle:       commitTitle,
			ActorName:         actorName,
			Spec:              *ir,
		})
		if createErr != nil {
			return fmt.Errorf("create workflow run for %s: %w", wfPath, createErr)
		}
		c.markTriggered(meta.TenantID, meta.FullName, wfPath, env.Data.OID)
		c.logger.InfoContext(ctx, "triggered push workflow run",
			"tenant_id", meta.TenantID, "repo_id", meta.FullName, "workflow_path", wfPath,
			"ref", env.Data.Ref, "commit_oid", env.Data.OID)
	}
	return nil
}

func (c *CoreRefConsumer) resolveRepo(ctx context.Context, coreTenant, coreRepo string) (RepoMetadata, error) {
	if c.repos != nil {
		meta, err := c.repos.ResolveByCoreKeys(ctx, coreTenant, coreRepo)
		if err == nil && meta.FullName != "" {
			if meta.TenantID == "" {
				meta.TenantID = coreTenant
			}
			if meta.CoreTenantID == "" {
				meta.CoreTenantID = coreTenant
			}
			if meta.CoreRepoID == "" {
				meta.CoreRepoID = coreRepo
			}
			if meta.DefaultBranch == "" {
				meta.DefaultBranch = "main"
			}
			return meta, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return RepoMetadata{}, fmt.Errorf("resolve catalog repo (%s/%s): %w", coreTenant, coreRepo, err)
		}
	}
	fullName := coreRepo
	if !strings.Contains(fullName, "/") {
		fullName = coreTenant + "/" + coreRepo
	}
	return RepoMetadata{
		TenantID:      coreTenant,
		FullName:      fullName,
		CoreTenantID:  coreTenant,
		CoreRepoID:    coreRepo,
		DefaultBranch: "main",
	}, nil
}

func (c *CoreRefConsumer) alreadyTriggered(ctx context.Context, tenantID, repoID, workflowPath, commitOID string) (bool, error) {
	key := dedupRunKey(tenantID, repoID, workflowPath, commitOID)
	c.dedupMu.Lock()
	_, ok := c.seen[key]
	c.dedupMu.Unlock()
	if ok {
		return true, nil
	}
	existing, err := c.svc.ListWorkflowRuns(ctx, ListRunsFilter{RepoID: repoID, Limit: 200})
	if err != nil {
		return false, err
	}
	for _, r := range existing {
		if r.WorkflowPath == workflowPath && r.CommitOID == commitOID {
			c.markTriggered(tenantID, repoID, workflowPath, commitOID)
			return true, nil
		}
	}
	return false, nil
}

func (c *CoreRefConsumer) markTriggered(tenantID, repoID, workflowPath, commitOID string) {
	key := dedupRunKey(tenantID, repoID, workflowPath, commitOID)
	c.dedupMu.Lock()
	c.seen[key] = struct{}{}
	c.dedupMu.Unlock()
}

func dedupRunKey(tenantID, repoID, workflowPath, commitOID string) string {
	return tenantID + "\x00" + repoID + "\x00" + workflowPath + "\x00" + commitOID
}

func extractCommitTitle(msg string, maxRunes int) string {
	for _, rawLine := range strings.Split(msg, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		if maxRunes > 0 && utf8.RuneCountInString(line) > maxRunes {
			runes := []rune(line)
			if maxRunes == 1 {
				return string(runes[:1])
			}
			return strings.TrimRight(string(runes[:maxRunes-1]), " \t") + "…"
		}
		return line
	}
	return ""
}

func extractActorName(authorName, authorEmail string) string {
	if name := strings.TrimSpace(authorName); name != "" {
		return name
	}
	email := strings.TrimSpace(authorEmail)
	if email == "" {
		return ""
	}
	if at := strings.Index(email, "@"); at > 0 {
		return strings.TrimSpace(email[:at])
	}
	if strings.Contains(email, "@") {
		return ""
	}
	return email
}

func parseCoreRefEnvelope(subject string, raw []byte) (CoreRefUpdatedEnvelope, error) {
	var env CoreRefUpdatedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: unmarshal core ref.updated: %w", ErrInvalidArgument, err)
	}
	env.Data.normalize()
	if (env.Data.Ref == "" || env.Data.OID == "") && len(env.Payload) > 0 {
		var payloadData CoreRefUpdateData
		if err := json.Unmarshal(env.Payload, &payloadData); err != nil {
			return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: unmarshal core ref.updated payload: %w", ErrInvalidArgument, err)
		}
		payloadData.normalize()
		if env.Data.Ref == "" {
			env.Data.Ref = payloadData.Ref
		}
		if env.Data.OID == "" {
			env.Data.OID = payloadData.OID
		}
		if env.Data.PrevOID == "" {
			env.Data.PrevOID = payloadData.PrevOID
		}
		if env.Data.ActorID == "" {
			env.Data.ActorID = payloadData.ActorID
		}
	}

	if subjTenant, subjRepo, ok := parseCoreSubject(subject); ok {
		if env.TenantID == "" {
			env.TenantID = subjTenant
		} else if !tenant.Match(subjTenant, env.TenantID) {
			return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: subject tenant %q != envelope tenant %q", ErrTenantMismatch, subjTenant, env.TenantID)
		}
		if env.RepoID == "" {
			env.RepoID = subjRepo
		}
	}

	if env.TenantID == "" || env.RepoID == "" || env.Data.Ref == "" || env.Data.OID == "" {
		return CoreRefUpdatedEnvelope{}, fmt.Errorf("%w: missing required ref.updated fields", ErrInvalidArgument)
	}
	return env, nil
}

func parseCoreSubject(subject string) (tenantID, repoID string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) >= 4 && parts[0] == "stravin" && parts[1] == "core" {
		return parts[2], parts[3], true
	}
	return "", "", false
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

func isGitTreeNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
		return true
	}
	return false
}

// matchesPushTrigger reports whether any workflow trigger matches a push to branchName.
func matchesPushTrigger(triggers []workflow.TriggerIR, branchName string) bool {
	for _, tr := range triggers {
		if !strings.EqualFold(strings.TrimSpace(tr.Event), "push") {
			continue
		}
		if len(tr.Branches) == 0 {
			return true
		}
		for _, pattern := range tr.Branches {
			if matchBranchPattern(strings.TrimSpace(pattern), branchName) {
				return true
			}
		}
	}
	return false
}

func matchBranchPattern(pattern, branch string) bool {
	if pattern == "" {
		return false
	}
	pattern = strings.TrimPrefix(pattern, "refs/heads/")
	if pattern == "*" || pattern == "**" || pattern == branch {
		return true
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return branch == prefix || strings.HasPrefix(branch, prefix+"/")
	}
	matched, err := path.Match(pattern, branch)
	return err == nil && matched
}

func isPermanentCoreEventError(err error) bool {
	if err == nil {
		return false
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var timeErr *time.ParseError
	return errors.Is(err, ErrInvalidArgument) ||
		errors.Is(err, ErrTenantMismatch) ||
		errors.As(err, &syntaxErr) ||
		errors.As(err, &typeErr) ||
		errors.As(err, &timeErr)
}

func (c *CoreRefConsumer) processJetStreamMsg(ctx context.Context, msg jetstream.Msg) {
	msgCtx := telemetry.ExtractNATS(ctx, msg.Headers())
	msgCtx, span := otel.Tracer("stravin-run").Start(msgCtx, "nats.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	if handleErr := c.HandleMessage(msgCtx, msg.Subject(), msg.Data()); handleErr != nil {
		if isPermanentCoreEventError(handleErr) {
			c.logger.ErrorContext(msgCtx, "terminating invalid core ref.updated message", "subject", msg.Subject(), "err", handleErr)
			telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "term")
			_ = msg.Term()
			return
		}
		c.logger.ErrorContext(msgCtx, "failed to process core ref.updated", "subject", msg.Subject(), "err", handleErr)
		telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "nak")
		_ = msg.NakWithDelay(events.DefaultNakDelay)
		return
	}
	telemetry.RecordEventConsumed(msgCtx, StreamCore, msg.Subject(), "ack")
	_ = msg.Ack()
}

// StartJetStream binds the durable run-core-refs consumer on STRAVIN_CORE and consumes until ctx is cancelled.
func (c *CoreRefConsumer) StartJetStream(ctx context.Context, js jetstream.JetStream) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamCore, jetstream.ConsumerConfig{
		Durable:       CoreRefConsumerName,
		FilterSubject: CoreRefFilterSubj,
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    events.DefaultConsumerMaxDeliver,
		BackOff:       events.DefaultConsumerBackOff(),
	})
	if err != nil {
		return fmt.Errorf("bind consumer %s: %w", CoreRefConsumerName, err)
	}

	cc, err := cons.Consume(func(msg jetstream.Msg) {
		c.processJetStreamMsg(ctx, msg)
	})
	if err != nil {
		return fmt.Errorf("consume %s: %w", CoreRefConsumerName, err)
	}
	defer cc.Stop()

	<-ctx.Done()
	return nil
}
