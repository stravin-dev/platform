package review

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestAuthOrgConsumer_CascadesNestedOrgDeletion(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, nil)
	consumer := NewAuthOrgConsumer(svc, nil)

	ctx := tenant.WithTenant(context.Background(), "acme")
	now := time.Now().UTC()
	for _, repo := range []*Repository{
		{ID: "repo_1", TenantID: "acme", OwnerType: RepoOwnerTypeOrg, OwnerSlug: "corp/eng", Name: "api", FullName: "corp/eng/api", Visibility: RepoVisibilityPrivate, DefaultBranch: "main", CreatedAt: now, UpdatedAt: now},
		{ID: "repo_2", TenantID: "acme", OwnerType: RepoOwnerTypeOrg, OwnerSlug: "corp/eng/payments", Name: "ledger", FullName: "corp/eng/payments/ledger", Visibility: RepoVisibilityPrivate, DefaultBranch: "main", CreatedAt: now, UpdatedAt: now},
		{ID: "repo_3", TenantID: "acme", OwnerType: RepoOwnerTypeOrg, OwnerSlug: "corp/sales", Name: "crm", FullName: "corp/sales/crm", Visibility: RepoVisibilityPrivate, DefaultBranch: "main", CreatedAt: now, UpdatedAt: now},
	} {
		if err := store.CreateRepository(ctx, repo); err != nil {
			t.Fatalf("CreateRepository(%s): %v", repo.FullName, err)
		}
	}

	payload, _ := json.Marshal(OrgDeletedPayload{
		TenantID:        "acme",
		OrgID:           "org_eng",
		OrgSlug:         "eng",
		OrgFullPath:     "corp/eng",
		DeletedOrgIDs:   []string{"org_eng", "org_payments"},
		DeletedOrgPaths: []string{"corp/eng", "corp/eng/payments"},
		DeletedBy:       "usr_owner",
	})
	envBytes, _ := json.Marshal(events.Envelope{
		EventID:    "evt_1",
		EventType:  EventAuthOrgDeleted,
		TenantID:   "acme",
		ActorID:    "usr_owner",
		OccurredAt: now,
		Payload:    payload,
	})

	if err := consumer.HandleMessage(context.Background(), "stravin.auth.acme.org.deleted", envBytes); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if _, err := store.GetRepositoryByOwnerName(ctx, "acme", "corp/eng", "api"); err == nil {
		t.Fatalf("expected corp/eng/api to be cascade deleted")
	}
	if _, err := store.GetRepositoryByOwnerName(ctx, "acme", "corp/eng/payments", "ledger"); err == nil {
		t.Fatalf("expected corp/eng/payments/ledger to be cascade deleted")
	}
	if _, err := store.GetRepositoryByOwnerName(ctx, "acme", "corp/sales", "crm"); err != nil {
		t.Fatalf("expected unrelated corp/sales/crm to remain, got err=%v", err)
	}
}
