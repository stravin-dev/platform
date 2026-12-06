package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/pkg/tenant"
)

const (
	// GitDataServiceName matches stravin-dev/core's canonical gRPC service identifier.
	GitDataServiceName = "stravin.core.v1.GitData"
	// GitDataInitRepoMethod is the full gRPC method path for InitRepo.
	GitDataInitRepoMethod = "/" + GitDataServiceName + "/InitRepo"
	// GitDataGetDiffMethod is the full gRPC method path for GetDiff.
	GitDataGetDiffMethod = "/" + GitDataServiceName + "/GetDiff"
	// GitDataGetBlobMethod is the full gRPC method path for GetBlob.
	GitDataGetBlobMethod = "/" + GitDataServiceName + "/GetBlob"
	// GitDataListTreeMethod is the full gRPC method path for ListTree.
	GitDataListTreeMethod = "/" + GitDataServiceName + "/ListTree"
	// GitDataListRefsMethod is the full gRPC method path for ListRefs.
	GitDataListRefsMethod = "/" + GitDataServiceName + "/ListRefs"
	// GitDataGetCommitLogMethod is the full gRPC method path for GetCommitLog.
	GitDataGetCommitLogMethod = "/" + GitDataServiceName + "/GetCommitLog"
	// GitDataMergeRefsMethod is the full gRPC method path for MergeRefs.
	GitDataMergeRefsMethod = "/" + GitDataServiceName + "/MergeRefs"
	// GitDataDeleteRefMethod is the full gRPC method path for DeleteRef.
	GitDataDeleteRefMethod = "/" + GitDataServiceName + "/DeleteRef"
	// GitDataListChangedPathsMethod is the full gRPC method path for ListChangedPaths.
	GitDataListChangedPathsMethod = "/" + GitDataServiceName + "/ListChangedPaths"
	// GitDataCodecName matches stravin-dev/core's registered JSON codec name.
	GitDataCodecName = "stravin-gitdata"

	// HeaderTenantID is the mandatory gRPC metadata key carrying tenant_id.
	HeaderTenantID = tenant.MetadataKey
	// HeaderRepoID is the mandatory gRPC metadata key carrying repo_id.
	HeaderRepoID = "x-stravin-repo-id"
	// HeaderActorID carries the optional actor_id for audit trails.
	HeaderActorID = "x-stravin-actor-id"
	// HeaderAuthorization carries the internal gRPC bearer token for stravin-core.
	HeaderAuthorization = "authorization"
	// HeaderTraceparent carries W3C trace context across gRPC boundaries.
	HeaderTraceparent = "traceparent"
	// EnvInternalGRPCToken is the env var carrying the shared internal gRPC bearer token.
	EnvInternalGRPCToken = "STRAVIN_INTERNAL_GRPC_TOKEN" //nolint:gosec // G101: environment variable name, not a credential
)

func init() {
	encoding.RegisterCodec(gitDataCodec{})
}

type gitDataCodec struct{}

func (gitDataCodec) Name() string { return GitDataCodecName }

func (gitDataCodec) Marshal(v any) ([]byte, error) {
	if v == nil {
		return nil, fmt.Errorf("gitdata: cannot marshal nil payload")
	}
	return json.Marshal(v)
}

func (gitDataCodec) Unmarshal(data []byte, v any) error {
	if v == nil {
		return fmt.Errorf("gitdata: cannot unmarshal into nil payload")
	}
	return json.Unmarshal(data, v)
}

// GetDiffRequest matches stravin-dev/core internal/rpc/gitdata.go.
type GetDiffRequest struct {
	TenantID      string `json:"tenant_id"`
	RepoID        string `json:"repo_id"`
	BaseOID       string `json:"base_oid,omitempty"`
	HeadOID       string `json:"head_oid"`
	ThreeDot      bool   `json:"three_dot,omitempty"`
	ContextLines  uint32 `json:"context_lines,omitempty"`
	MaxFiles      uint32 `json:"max_files,omitempty"`
	MaxPatchBytes uint64 `json:"max_patch_bytes,omitempty"`
	PageToken     string `json:"page_token,omitempty"`
}

// GetDiffResponse matches stravin-dev/core internal/rpc/gitdata.go.
type GetDiffResponse struct {
	BaseOID       string          `json:"base_oid"`
	HeadOID       string          `json:"head_oid"`
	MergeBaseOID  string          `json:"merge_base_oid,omitempty"`
	Files         []DiffFileEntry `json:"files"`
	NextPageToken string          `json:"next_page_token,omitempty"`
}

// DiffFileEntry matches stravin-dev/core internal/rpc/gitdata.go.
type DiffFileEntry struct {
	Path           string     `json:"path"`
	OldPath        string     `json:"old_path,omitempty"`
	ChangeKind     string     `json:"change_kind"`
	MimeType       string     `json:"mime_type"`
	IsBinary       bool       `json:"is_binary"`
	OldBlobOID     string     `json:"old_blob_oid,omitempty"`
	NewBlobOID     string     `json:"new_blob_oid,omitempty"`
	OldSizeBytes   uint64     `json:"old_size_bytes"`
	NewSizeBytes   uint64     `json:"new_size_bytes"`
	Additions      uint32     `json:"additions"`
	Deletions      uint32     `json:"deletions"`
	Hunks          []DiffHunk `json:"hunks"`
	UnifiedPatch   []byte     `json:"unified_patch,omitempty"`
	PatchTruncated bool       `json:"patch_truncated,omitempty"`
}

// DiffHunk matches stravin-dev/core internal/rpc/gitdata.go.
type DiffHunk struct {
	OldStart uint32     `json:"old_start"`
	OldLines uint32     `json:"old_lines"`
	NewStart uint32     `json:"new_start"`
	NewLines uint32     `json:"new_lines"`
	Header   string     `json:"header"`
	Lines    []DiffLine `json:"lines"`
}

// DiffLine matches stravin-dev/core internal/rpc/gitdata.go.
type DiffLine struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
	OldLine uint32 `json:"old_line,omitempty"`
	NewLine uint32 `json:"new_line,omitempty"`
}

// GetBlobRequest matches stravin-dev/core internal/rpc/gitdata.go.
type GetBlobRequest struct {
	TenantID string `json:"tenant_id"`
	RepoID   string `json:"repo_id"`
	BlobOID  string `json:"blob_oid"`
	MaxBytes uint64 `json:"max_bytes,omitempty"`
}

// BlobChunk matches stravin-dev/core internal/rpc/gitdata.go.
type BlobChunk struct {
	Data       []byte `json:"data,omitempty"`
	TotalBytes uint64 `json:"total_bytes,omitempty"`
	EOF        bool   `json:"eof,omitempty"`
}

// ListTreeRequest matches stravin-dev/core internal/rpc/gitdata.go.
type ListTreeRequest struct {
	TenantID  string `json:"tenant_id"`
	RepoID    string `json:"repo_id"`
	CommitOID string `json:"commit_oid,omitempty"`
	TreeOID   string `json:"tree_oid,omitempty"`
	Path      string `json:"path,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
}

// ListTreeResponse matches stravin-dev/core internal/rpc/gitdata.go.
type ListTreeResponse struct {
	TreeOID string      `json:"tree_oid"`
	Entries []TreeEntry `json:"entries"`
}

// TreeEntry matches stravin-dev/core internal/rpc/gitdata.go.
type TreeEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Mode      string `json:"mode"`
	Type      string `json:"type"`
	OID       string `json:"oid"`
	SizeBytes uint64 `json:"size_bytes"`
}

// ListRefsRequest matches stravin-dev/core internal/rpc/gitdata.go.
type ListRefsRequest struct {
	TenantID string `json:"tenant_id"`
	RepoID   string `json:"repo_id"`
	Prefix   string `json:"prefix,omitempty"`
	Limit    uint32 `json:"limit,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

// ListRefsResponse matches stravin-dev/core internal/rpc/gitdata.go.
type ListRefsResponse struct {
	DefaultBranch string     `json:"default_branch"`
	HeadOID       string     `json:"head_oid,omitempty"`
	Refs          []RefEntry `json:"refs"`
	BranchCount   uint32     `json:"branch_count"`
	TagCount      uint32     `json:"tag_count"`
	NextCursor    string     `json:"next_cursor,omitempty"`
}

// RefEntry matches stravin-dev/core internal/rpc/gitdata.go.
type RefEntry struct {
	Name      string `json:"name"`
	ShortName string `json:"short_name"`
	TargetOID string `json:"target_oid"`
	Kind      string `json:"kind"` // "branch" | "tag" | "other"
	IsDefault bool   `json:"is_default,omitempty"`
}

// GetCommitLogRequest matches stravin-dev/core internal/rpc/gitdata.go.
type GetCommitLogRequest struct {
	TenantID               string `json:"tenant_id"`
	RepoID                 string `json:"repo_id"`
	Ref                    string `json:"ref,omitempty"`
	Path                   string `json:"path,omitempty"`
	Limit                  uint32 `json:"limit,omitempty"`
	IncludePathLastCommits bool   `json:"include_path_last_commits,omitempty"`
}

// GetCommitLogResponse matches stravin-dev/core internal/rpc/gitdata.go.
type GetCommitLogResponse struct {
	TotalCommits    uint64                   `json:"total_commits"`
	Commits         []CommitEntry            `json:"commits"`
	TreePathCommits map[string]CommitSummary `json:"tree_path_commits,omitempty"`
}

// CommitEntry matches stravin-dev/core internal/rpc/gitdata.go.
type CommitEntry struct {
	OID            string   `json:"oid"`
	ShortOID       string   `json:"short_oid"`
	TreeOID        string   `json:"tree_oid"`
	ParentOIDs     []string `json:"parent_oids"`
	AuthorName     string   `json:"author_name"`
	AuthorEmail    string   `json:"author_email"`
	AuthorTime     string   `json:"author_time"`
	CommitterName  string   `json:"committer_name"`
	CommitterEmail string   `json:"committer_email"`
	CommitterTime  string   `json:"committer_time"`
	Subject        string   `json:"subject"`
	Body           string   `json:"body,omitempty"`
	RawSignature   string   `json:"raw_signature,omitempty"`
	SignedPayload  string   `json:"signed_payload,omitempty"`
}

// CommitSummary matches stravin-dev/core internal/rpc/gitdata.go.
type CommitSummary struct {
	OID        string `json:"oid"`
	ShortOID   string `json:"short_oid"`
	Subject    string `json:"subject"`
	AuthorName string `json:"author_name"`
	AuthorTime string `json:"author_time"`
}

// InitFile represents a single file committed by GitData.InitRepo.
type InitFile struct {
	Path    string `json:"path"`
	Content []byte `json:"content"`
}

// InitRepoRequest matches stravin-dev/core internal/rpc/gitdata.go.
type InitRepoRequest struct {
	TenantID      string     `json:"tenant_id"`
	RepoID        string     `json:"repo_id"`
	DefaultBranch string     `json:"default_branch,omitempty"`
	AuthorName    string     `json:"author_name,omitempty"`
	AuthorEmail   string     `json:"author_email,omitempty"`
	CommitMessage string     `json:"commit_message,omitempty"`
	Files         []InitFile `json:"files"`
}

// InitRepoResponse matches stravin-dev/core internal/rpc/gitdata.go.
type InitRepoResponse struct {
	DefaultBranch string `json:"default_branch"`
	CommitOID     string `json:"commit_oid"`
	TreeOID       string `json:"tree_oid"`
}

// MergeRefsRequest matches stravin-dev/core internal/rpc/gitdata.go.
type MergeRefsRequest struct {
	TenantID           string `json:"tenant_id"`
	RepoID             string `json:"repo_id"`
	BaseRef            string `json:"base_ref"`
	HeadRef            string `json:"head_ref"`
	ExpectedBaseOID    string `json:"expected_base_oid,omitempty"`
	ExpectedHeadOID    string `json:"expected_head_oid,omitempty"`
	Strategy           string `json:"strategy,omitempty"` // "merge" (default), "squash", "rebase"
	AuthorName         string `json:"author_name,omitempty"`
	AuthorEmail        string `json:"author_email,omitempty"`
	CommitMessage      string `json:"commit_message,omitempty"`
	DeleteSourceBranch bool   `json:"delete_source_branch,omitempty"`
}

// MergeRefsResponse matches stravin-dev/core internal/rpc/gitdata.go.
type MergeRefsResponse struct {
	MergeCommitOID  string `json:"merge_commit_oid"`
	BaseRef         string `json:"base_ref"`
	PreviousBaseOID string `json:"previous_base_oid"`
	HeadOID         string `json:"head_oid"`
	Strategy        string `json:"strategy"`
}

// DeleteRefRequest matches stravin-dev/core internal/rpc/gitdata.go.
type DeleteRefRequest struct {
	TenantID    string `json:"tenant_id"`
	RepoID      string `json:"repo_id"`
	RefName     string `json:"ref_name"`
	ExpectedOID string `json:"expected_oid,omitempty"`
}

// DeleteRefResponse matches stravin-dev/core internal/rpc/gitdata.go.
type DeleteRefResponse struct {
	Deleted     bool   `json:"deleted"`
	RefName     string `json:"ref_name"`
	PreviousOID string `json:"previous_oid"`
}

// DefaultMaxChangedPaths is the hard ceiling for GitData.ListChangedPaths (ADR-0007 §2.1).
const DefaultMaxChangedPaths = 100_000

// ListChangedPathsRequest matches stravin-dev/core internal/rpc/gitdata.go.
type ListChangedPathsRequest struct {
	TenantID string `json:"tenant_id"`
	RepoID   string `json:"repo_id"`
	BaseOID  string `json:"base_oid,omitempty"`
	HeadOID  string `json:"head_oid"`
	ThreeDot bool   `json:"three_dot,omitempty"`
	MaxPaths uint32 `json:"max_paths,omitempty"`
}

// ChangedPath matches stravin-dev/core internal/rpc/gitdata.go.
type ChangedPath struct {
	OldPath    string `json:"old_path,omitempty"`
	NewPath    string `json:"new_path,omitempty"`
	ChangeKind string `json:"change_kind"`
}

// GitDataClient abstracts Core's GitData gRPC service for dependency inversion and testing.
type GitDataClient interface {
	InitRepo(ctx context.Context, req *InitRepoRequest) (*InitRepoResponse, error)
	GetDiff(ctx context.Context, req *GetDiffRequest) (*GetDiffResponse, error)
	GetBlob(ctx context.Context, req *GetBlobRequest) ([]byte, error)
	ListTree(ctx context.Context, req *ListTreeRequest) (*ListTreeResponse, error)
	ListRefs(ctx context.Context, req *ListRefsRequest) (*ListRefsResponse, error)
	GetCommitLog(ctx context.Context, req *GetCommitLogRequest) (*GetCommitLogResponse, error)
	MergeRefs(ctx context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error)
	DeleteRef(ctx context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error)
	ListChangedPaths(ctx context.Context, req *ListChangedPathsRequest) ([]ChangedPath, error)
}

// CoreGitDataOption configures a CoreGitDataClient.
type CoreGitDataOption func(*CoreGitDataClient)

// WithInternalGRPCToken sets the internal bearer token sent to stravin-core's gRPC server.
func WithInternalGRPCToken(token string) CoreGitDataOption {
	return func(c *CoreGitDataClient) {
		c.internalToken = strings.TrimSpace(token)
	}
}

// CoreGitDataClient invokes stravin-dev/core's GitData gRPC service using the exact stravin-gitdata wire codec.
type CoreGitDataClient struct {
	cc            grpc.ClientConnInterface
	internalToken string
}

// NewCoreGitDataClient creates a gRPC-backed GitDataClient.
func NewCoreGitDataClient(cc grpc.ClientConnInterface, opts ...CoreGitDataOption) *CoreGitDataClient {
	c := &CoreGitDataClient{
		cc:            cc,
		internalToken: strings.TrimSpace(os.Getenv(EnvInternalGRPCToken)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *CoreGitDataClient) prepareContext(ctx context.Context, tenantID, repoID string) (context.Context, error) {
	if tenantID == "" || repoID == "" {
		return nil, status.Error(codes.InvalidArgument, "gitdata: tenant_id and repo_id are required")
	}
	if strings.Contains(tenantID, "/") || strings.Contains(repoID, "/") {
		return nil, status.Error(codes.InvalidArgument, "gitdata: tenant_id and repo_id must not contain '/'")
	}
	if ctxTenant, err := tenant.FromContext(ctx); err == nil {
		if !tenant.Match(ctxTenant, tenantID) {
			return nil, fmt.Errorf("%w: context tenant does not match request tenant", ErrTenantMismatch)
		}
	}

	pairs := []string{
		HeaderTenantID, tenantID,
		HeaderRepoID, repoID,
	}
	if c.internalToken != "" {
		pairs = append(pairs, HeaderAuthorization, "Bearer "+c.internalToken)
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	for _, k := range carrier.Keys() {
		if v := carrier.Get(k); v != "" {
			pairs = append(pairs, k, v)
		}
	}
	return metadata.AppendToOutgoingContext(ctx, pairs...), nil
}

func startGitDataSpan(ctx context.Context, method, tenantID, repoID string) (context.Context, trace.Span) {
	return otel.Tracer("stravin-gitdata-client").Start(
		ctx,
		method,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("rpc.system", "grpc"),
			attribute.String("rpc.service", GitDataServiceName),
			attribute.String("rpc.method", method),
			attribute.String("tenant_id", tenantID),
			attribute.String("repo_id", repoID),
		),
	)
}

func endGitDataSpan(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
	}
	span.End()
}

// InitRepo invokes /stravin.core.v1.GitData/InitRepo to create an initial commit on a new repository.
func (c *CoreGitDataClient) InitRepo(ctx context.Context, req *InitRepoRequest) (resp *InitRepoResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: InitRepo request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataInitRepoMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(InitRepoResponse)
	if err := c.cc.Invoke(outCtx, GitDataInitRepoMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata InitRepo: %w", err)
	}
	return out, nil
}

// GetDiff invokes /stravin.core.v1.GitData/GetDiff with mandatory tenant metadata.
func (c *CoreGitDataClient) GetDiff(ctx context.Context, req *GetDiffRequest) (resp *GetDiffResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: GetDiff request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataGetDiffMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(GetDiffResponse)
	if err := c.cc.Invoke(outCtx, GitDataGetDiffMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata GetDiff: %w", err)
	}
	return out, nil
}

// GetBlob invokes /stravin.core.v1.GitData/GetBlob server-streaming RPC and aggregates chunks up to MaxBytes.
func (c *CoreGitDataClient) GetBlob(ctx context.Context, req *GetBlobRequest) (data []byte, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: GetBlob request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataGetBlobMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	desc := &grpc.StreamDesc{
		StreamName:    "GetBlob",
		ServerStreams: true,
		ClientStreams: false,
	}
	cs, err := c.cc.NewStream(outCtx, desc, GitDataGetBlobMethod, grpc.ForceCodec(gitDataCodec{}))
	if err != nil {
		return nil, fmt.Errorf("gitdata GetBlob stream: %w", err)
	}
	if err := cs.SendMsg(req); err != nil {
		return nil, fmt.Errorf("gitdata GetBlob send: %w", err)
	}
	if err := cs.CloseSend(); err != nil {
		return nil, fmt.Errorf("gitdata GetBlob close send: %w", err)
	}

	var buf []byte
	for {
		chunk := new(BlobChunk)
		err := cs.RecvMsg(chunk)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("gitdata GetBlob recv: %w", err)
		}
		if len(chunk.Data) > 0 {
			if req.MaxBytes > 0 && uint64(len(buf))+uint64(len(chunk.Data)) > req.MaxBytes {
				return nil, fmt.Errorf("gitdata GetBlob: stream exceeded max_bytes (%d)", req.MaxBytes)
			}
			buf = append(buf, chunk.Data...)
		}
		if chunk.EOF {
			break
		}
	}
	return buf, nil
}

// ListTree invokes /stravin.core.v1.GitData/ListTree with mandatory tenant metadata.
func (c *CoreGitDataClient) ListTree(ctx context.Context, req *ListTreeRequest) (resp *ListTreeResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: ListTree request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataListTreeMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(ListTreeResponse)
	if err := c.cc.Invoke(outCtx, GitDataListTreeMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata ListTree: %w", err)
	}
	return out, nil
}

// ListRefs invokes /stravin.core.v1.GitData/ListRefs with mandatory tenant metadata.
func (c *CoreGitDataClient) ListRefs(ctx context.Context, req *ListRefsRequest) (resp *ListRefsResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: ListRefs request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataListRefsMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(ListRefsResponse)
	if err := c.cc.Invoke(outCtx, GitDataListRefsMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata ListRefs: %w", err)
	}
	return out, nil
}

// GetCommitLog invokes /stravin.core.v1.GitData/GetCommitLog with mandatory tenant metadata.
func (c *CoreGitDataClient) GetCommitLog(ctx context.Context, req *GetCommitLogRequest) (resp *GetCommitLogResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: GetCommitLog request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataGetCommitLogMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(GetCommitLogResponse)
	if err := c.cc.Invoke(outCtx, GitDataGetCommitLogMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata GetCommitLog: %w", err)
	}
	return out, nil
}

// MergeRefs invokes /stravin.core.v1.GitData/MergeRefs to execute a server-side Git merge.
func (c *CoreGitDataClient) MergeRefs(ctx context.Context, req *MergeRefsRequest) (resp *MergeRefsResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: MergeRefs request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataMergeRefsMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(MergeRefsResponse)
	if err := c.cc.Invoke(outCtx, GitDataMergeRefsMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata MergeRefs: %w", err)
	}
	return out, nil
}

// DeleteRef invokes /stravin.core.v1.GitData/DeleteRef to delete a repository ref.
func (c *CoreGitDataClient) DeleteRef(ctx context.Context, req *DeleteRefRequest) (resp *DeleteRefResponse, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: DeleteRef request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataDeleteRefMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := new(DeleteRefResponse)
	if err := c.cc.Invoke(outCtx, GitDataDeleteRefMethod, req, out, grpc.ForceCodec(gitDataCodec{})); err != nil {
		return nil, fmt.Errorf("gitdata DeleteRef: %w", err)
	}
	return out, nil
}

// ListChangedPaths invokes /stravin.core.v1.GitData/ListChangedPaths server-streaming RPC
// and collects all changed paths up to MaxPaths (default 100,000), failing closed above the ceiling.
func (c *CoreGitDataClient) ListChangedPaths(ctx context.Context, req *ListChangedPathsRequest) (paths []ChangedPath, err error) {
	if req == nil {
		return nil, fmt.Errorf("%w: ListChangedPaths request is nil", ErrInvalidArgument)
	}
	ctx, span := startGitDataSpan(ctx, GitDataListChangedPathsMethod, req.TenantID, req.RepoID)
	defer func() { endGitDataSpan(span, err) }()
	outCtx, err := c.prepareContext(ctx, req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}

	wireReq := *req
	maxPaths := int(wireReq.MaxPaths)
	if maxPaths <= 0 {
		maxPaths = DefaultMaxChangedPaths
		wireReq.MaxPaths = DefaultMaxChangedPaths
	}

	desc := &grpc.StreamDesc{
		StreamName:    "ListChangedPaths",
		ServerStreams: true,
		ClientStreams: false,
	}
	cs, err := c.cc.NewStream(outCtx, desc, GitDataListChangedPathsMethod, grpc.ForceCodec(gitDataCodec{}))
	if err != nil {
		return nil, fmt.Errorf("gitdata ListChangedPaths stream: %w", err)
	}
	if err := cs.SendMsg(&wireReq); err != nil {
		return nil, fmt.Errorf("gitdata ListChangedPaths send: %w", err)
	}
	if err := cs.CloseSend(); err != nil {
		return nil, fmt.Errorf("gitdata ListChangedPaths close send: %w", err)
	}

	out := make([]ChangedPath, 0, 64)
	for {
		entry := new(ChangedPath)
		recvErr := cs.RecvMsg(entry)
		if errors.Is(recvErr, io.EOF) {
			break
		}
		if recvErr != nil {
			if st, ok := status.FromError(recvErr); ok && (st.Code() == codes.ResourceExhausted || strings.Contains(st.Message(), "PATH_LIMIT_EXCEEDED")) {
				return nil, fmt.Errorf("%w: %w", ErrCodeownersDiffTooLarge, recvErr)
			}
			return nil, fmt.Errorf("gitdata ListChangedPaths recv: %w", recvErr)
		}
		if len(out) >= maxPaths {
			return nil, fmt.Errorf("%w: stream exceeded max_paths (%d)", ErrCodeownersDiffTooLarge, maxPaths)
		}
		out = append(out, *entry)
	}
	return out, nil
}
