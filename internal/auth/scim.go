package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	SCIMSchemaUser         = "urn:ietf:params:scim:schemas:core:2.0:User"
	SCIMSchemaGroup        = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SCIMSchemaListResponse = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SCIMSchemaPatchOp      = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SCIMSchemaError        = "urn:ietf:params:scim:api:messages:2.0:Error"
)

// GenerateSCIMToken creates a high-entropy tenant SCIM bearer token with prefix "strv_scim_",
// returning the plaintext secret (shown once), display prefix, and SHA-256 hex digest.
func GenerateSCIMToken() (plaintext, prefix, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("generate scim token entropy: %w", err)
	}
	plaintext = SCIMTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plaintext[:len(SCIMTokenPrefix)+6]
	hash = HashSecret(plaintext)
	return plaintext, prefix, hash, nil
}

// SCIMEmail represents an RFC 7643 SCIM user email entry.
type SCIMEmail struct {
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
}

// SCIMUser represents an RFC 7643 SCIM 2.0 User resource.
type SCIMUser struct {
	Schemas    []string    `json:"schemas"`
	ID         string      `json:"id,omitempty"`
	ExternalID string      `json:"externalId,omitempty"`
	UserName   string      `json:"userName"`
	Active     *bool       `json:"active,omitempty"`
	Emails     []SCIMEmail `json:"emails,omitempty"`
}

// SCIMGroupMember represents an RFC 7643 SCIM 2.0 Group member reference.
type SCIMGroupMember struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

// SCIMGroup represents an RFC 7643 SCIM 2.0 Group resource.
type SCIMGroup struct {
	Schemas     []string          `json:"schemas"`
	ID          string            `json:"id,omitempty"`
	ExternalID  string            `json:"externalId,omitempty"`
	DisplayName string            `json:"displayName"`
	Members     []SCIMGroupMember `json:"members,omitempty"`
	// Stravin optional extension for direct RBAC mapping on SCIM group creation/sync.
	MappedRepoID string `json:"mappedRepoId,omitempty"`
	MappedRole   Role   `json:"mappedRole,omitempty"`
}

// SCIMPatchOperation represents a single RFC 7644 PATCH operation.
type SCIMPatchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// SCIMPatchRequest represents an RFC 7644 SCIM 2.0 PatchOp payload.
type SCIMPatchRequest struct {
	Schemas    []string             `json:"schemas"`
	Operations []SCIMPatchOperation `json:"Operations"`
}

// SCIMListResponse represents an RFC 7644 SCIM 2.0 ListResponse wrapper.
type SCIMListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    any      `json:"Resources"`
}

// SCIM2DirectorySyncAdapter implements DirectorySyncAdapter for native SCIM 2.0 HTTP payloads.
type SCIM2DirectorySyncAdapter struct{}

var _ DirectorySyncAdapter = (*SCIM2DirectorySyncAdapter)(nil)

// NewSCIM2DirectorySyncAdapter constructs a native SCIM 2.0 DirectorySyncAdapter.
func NewSCIM2DirectorySyncAdapter() *SCIM2DirectorySyncAdapter {
	return &SCIM2DirectorySyncAdapter{}
}

// Source returns "scim2".
func (a *SCIM2DirectorySyncAdapter) Source() string { return "scim2" }

// ParseAndVerify parses an inbound SCIM 2.0 Users or Groups mutation into normalized DirectorySyncEvents.
func (a *SCIM2DirectorySyncAdapter) ParseAndVerify(_ context.Context, req InboundSyncRequest) ([]DirectorySyncEvent, error) {
	path := strings.TrimSuffix(strings.TrimSpace(req.Path), "/")
	switch {
	case strings.Contains(path, "/Users"):
		return a.parseUserMutation(req, path)
	case strings.Contains(path, "/Groups"):
		return a.parseGroupMutation(req, path)
	default:
		return nil, fmt.Errorf("%w: unsupported scim resource path %q", ErrInvalidInput, req.Path)
	}
}

func (a *SCIM2DirectorySyncAdapter) parseUserMutation(req InboundSyncRequest, path string) ([]DirectorySyncEvent, error) {
	resourceID := extractSCIMResourceID(path, "/Users")
	switch req.Method {
	case http.MethodDelete:
		if resourceID == "" {
			return nil, fmt.Errorf("%w: missing user id for scim DELETE", ErrInvalidInput)
		}
		return []DirectorySyncEvent{{
			Kind:        DirSyncDeactivateUser,
			TenantID:    req.TenantID,
			IdPID:       req.IdPID,
			ExternalSub: resourceID,
			Reason:      "scim_deleted",
		}}, nil

	case http.MethodPost, http.MethodPut:
		var u SCIMUser
		if err := json.Unmarshal(req.Body, &u); err != nil {
			return nil, fmt.Errorf("%w: invalid scim user json", ErrInvalidInput)
		}
		sub := nonEmpty(u.ExternalID, nonEmpty(resourceID, u.UserName))
		if sub == "" {
			return nil, fmt.Errorf("%w: scim user requires userName or externalId", ErrInvalidInput)
		}
		if u.Active != nil && !*u.Active {
			return []DirectorySyncEvent{{
				Kind:        DirSyncDeactivateUser,
				TenantID:    req.TenantID,
				IdPID:       req.IdPID,
				ExternalSub: sub,
				Reason:      "scim_deactivated",
			}}, nil
		}
		email := extractSCIMPrimaryEmail(u)
		if email == "" {
			return nil, fmt.Errorf("%w: scim user requires email or email userName", ErrInvalidInput)
		}
		return []DirectorySyncEvent{{
			Kind:          DirSyncUpsertUser,
			TenantID:      req.TenantID,
			IdPID:         req.IdPID,
			ExternalSub:   sub,
			Email:         email,
			EmailVerified: true,
		}}, nil

	case http.MethodPatch:
		if resourceID == "" {
			return nil, fmt.Errorf("%w: missing user id for scim PATCH", ErrInvalidInput)
		}
		var patch SCIMPatchRequest
		if err := json.Unmarshal(req.Body, &patch); err != nil {
			return nil, fmt.Errorf("%w: invalid scim patch json", ErrInvalidInput)
		}
		return parseSCIMUserPatch(req, resourceID, patch)

	default:
		return nil, fmt.Errorf("%w: unsupported scim user method %s", ErrInvalidInput, req.Method)
	}
}

func parseSCIMUserPatch(req InboundSyncRequest, resourceID string, patch SCIMPatchRequest) ([]DirectorySyncEvent, error) {
	var events []DirectorySyncEvent
	for _, op := range patch.Operations {
		opName := strings.ToLower(strings.TrimSpace(op.Op))
		if opName != "replace" && opName != "add" {
			continue
		}
		p := strings.ToLower(strings.TrimSpace(op.Path))
		if p == "active" {
			var active bool
			if err := json.Unmarshal(op.Value, &active); err != nil {
				return nil, fmt.Errorf("%w: invalid active boolean in scim patch", ErrInvalidInput)
			}
			if !active {
				events = append(events, DirectorySyncEvent{
					Kind:        DirSyncDeactivateUser,
					TenantID:    req.TenantID,
					IdPID:       req.IdPID,
					ExternalSub: resourceID,
					Reason:      "scim_deactivated",
				})
			}
			continue
		}
		if p == "" {
			var obj map[string]any
			if err := json.Unmarshal(op.Value, &obj); err != nil {
				return nil, fmt.Errorf("%w: invalid scim patch value object", ErrInvalidInput)
			}
			if v, ok := obj["active"]; ok {
				if active, ok := v.(bool); ok && !active {
					events = append(events, DirectorySyncEvent{
						Kind:        DirSyncDeactivateUser,
						TenantID:    req.TenantID,
						IdPID:       req.IdPID,
						ExternalSub: resourceID,
						Reason:      "scim_deactivated",
					})
				}
			}
		}
	}
	return events, nil
}

func (a *SCIM2DirectorySyncAdapter) parseGroupMutation(req InboundSyncRequest, path string) ([]DirectorySyncEvent, error) {
	resourceID := extractSCIMResourceID(path, "/Groups")
	switch req.Method {
	case http.MethodPost, http.MethodPut:
		var g SCIMGroup
		if err := json.Unmarshal(req.Body, &g); err != nil {
			return nil, fmt.Errorf("%w: invalid scim group json", ErrInvalidInput)
		}
		groupID := nonEmpty(g.ExternalID, nonEmpty(resourceID, g.DisplayName))
		if groupID == "" || strings.TrimSpace(g.DisplayName) == "" {
			return nil, fmt.Errorf("%w: scim group requires displayName", ErrInvalidInput)
		}
		members := make([]string, 0, len(g.Members))
		for _, m := range g.Members {
			if v := strings.TrimSpace(m.Value); v != "" {
				members = append(members, v)
			}
		}
		return []DirectorySyncEvent{{
			Kind:       DirSyncSyncGroup,
			TenantID:   req.TenantID,
			IdPID:      req.IdPID,
			GroupID:    groupID,
			GroupName:  strings.TrimSpace(g.DisplayName),
			MemberSubs: members,
		}}, nil

	case http.MethodPatch:
		if resourceID == "" {
			return nil, fmt.Errorf("%w: missing group id for scim PATCH", ErrInvalidInput)
		}
		var patch SCIMPatchRequest
		if err := json.Unmarshal(req.Body, &patch); err != nil {
			return nil, fmt.Errorf("%w: invalid scim group patch json", ErrInvalidInput)
		}
		var events []DirectorySyncEvent
		for _, op := range patch.Operations {
			opName := strings.ToLower(strings.TrimSpace(op.Op))
			switch opName {
			case "remove":
				var members []SCIMGroupMember
				if err := json.Unmarshal(op.Value, &members); err == nil {
					for _, m := range members {
						if v := strings.TrimSpace(m.Value); v != "" {
							events = append(events, DirectorySyncEvent{
								Kind:        DirSyncRemoveGroupMember,
								TenantID:    req.TenantID,
								IdPID:       req.IdPID,
								ExternalSub: v,
								GroupID:     resourceID,
							})
						}
					}
				}
			case "add", "replace":
				var members []SCIMGroupMember
				if err := json.Unmarshal(op.Value, &members); err == nil {
					subs := make([]string, 0, len(members))
					for _, m := range members {
						if v := strings.TrimSpace(m.Value); v != "" {
							subs = append(subs, v)
						}
					}
					events = append(events, DirectorySyncEvent{
						Kind:       DirSyncSyncGroup,
						TenantID:   req.TenantID,
						IdPID:      req.IdPID,
						GroupID:    resourceID,
						MemberSubs: subs,
					})
				}
			}
		}
		return events, nil

	default:
		return nil, fmt.Errorf("%w: unsupported scim group method %s", ErrInvalidInput, req.Method)
	}
}

func extractSCIMResourceID(path, marker string) string {
	idx := strings.Index(path, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimPrefix(path[idx+len(marker):], "/")
	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}
	return rest
}

func extractSCIMPrimaryEmail(u SCIMUser) string {
	var fallback string
	for _, e := range u.Emails {
		val := strings.ToLower(strings.TrimSpace(e.Value))
		if val == "" {
			continue
		}
		if e.Primary {
			return val
		}
		if fallback == "" {
			fallback = val
		}
	}
	if fallback != "" {
		return fallback
	}
	if strings.Contains(u.UserName, "@") {
		return strings.ToLower(strings.TrimSpace(u.UserName))
	}
	return ""
}
