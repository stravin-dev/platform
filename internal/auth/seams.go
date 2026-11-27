package auth

import "context"

// ExternalIdentityAssertion is the canonical normalized assertion emitted by any
// Wave 4 IdentityProvider (native OIDC, optional WorkOS SSO, future SAML 2.0)
// per ADR-0003 and platform-auth.md §4.5.
type ExternalIdentityAssertion struct {
	TenantID      string   `json:"tenant_id"`
	IdPID         string   `json:"idp_id"`
	ExternalSub   string   `json:"external_sub"`
	Email         string   `json:"email"`
	EmailVerified bool     `json:"email_verified"`
	Groups        []string `json:"groups,omitempty"`
}

// BeginAuthRequest carries parameters to initiate an external SSO redirect.
type BeginAuthRequest struct {
	TenantID      string
	IdPID         string
	RedirectURI   string
	State         string
	Nonce         string
	PKCEChallenge string
}

// CallbackRequest carries inbound callback parameters from an external IdP.
type CallbackRequest struct {
	TenantID     string
	IdPID        string
	Code         string
	State        string
	Nonce        string
	PKCEVerifier string
	RedirectURI  string
	RawPayload   []byte
}

// IdentityProvider is the Wave 4 pluggable enterprise SSO login seam.
// External IdPs (Google OIDC, generic OIDC, WorkOS, SAML 2.0) implement this
// interface while stravin-auth remains the sole JWT issuer.
type IdentityProvider interface {
	Protocol() string // "oidc" | "workos" | "saml2"
	BeginAuth(ctx context.Context, req BeginAuthRequest) (redirectURL string, err error)
	CompleteAuth(ctx context.Context, req CallbackRequest) (ExternalIdentityAssertion, error)
}

// DirectorySyncEventKind identifies the normalized directory mutation type.
type DirectorySyncEventKind string

const (
	DirSyncUpsertUser        DirectorySyncEventKind = "UpsertUser"
	DirSyncDeactivateUser    DirectorySyncEventKind = "DeactivateUser"
	DirSyncSyncGroup         DirectorySyncEventKind = "SyncGroup"
	DirSyncRemoveGroupMember DirectorySyncEventKind = "RemoveGroupMember"
)

// DirectorySyncEvent is the normalized union consumed by stravin-auth's
// provisioning and revocation pipeline per platform-auth.md §4.6.
type DirectorySyncEvent struct {
	Kind          DirectorySyncEventKind `json:"kind"`
	TenantID      string                 `json:"tenant_id"`
	IdPID         string                 `json:"idp_id"`
	EventID       string                 `json:"event_id"`
	ExternalSub   string                 `json:"external_sub,omitempty"`
	Email         string                 `json:"email,omitempty"`
	EmailVerified bool                   `json:"email_verified,omitempty"`
	GroupID       string                 `json:"group_id,omitempty"`
	GroupName     string                 `json:"group_name,omitempty"`
	MemberSubs    []string               `json:"member_subs,omitempty"`
	Reason        string                 `json:"reason,omitempty"`
}

// InboundSyncRequest wraps a raw SCIM 2.0 or WorkOS Directory Sync HTTP request.
type InboundSyncRequest struct {
	TenantID string
	IdPID    string
	Method   string
	Path     string
	Headers  map[string]string
	Body     []byte
}

// DirectorySyncAdapter is the Wave 4 pluggable provisioning/deprovisioning seam
// normalizing native SCIM 2.0 and optional WorkOS Directory Sync webhooks.
type DirectorySyncAdapter interface {
	Source() string // "scim2" | "workos"
	ParseAndVerify(ctx context.Context, req InboundSyncRequest) ([]DirectorySyncEvent, error)
}
