package review

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestImmutableCoreIDsAndRouteMapPublishing(t *testing.T) {
	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("tnt_acme", "acme/eng/payments", false, map[string]string{
		"usr_alice": "owner",
	})
	gitData := NewInMemoryGitDataClient()
	routeMap := NewMemoryRouteMapPublisher()
	svc := NewService(
		store,
		WithOrgAuthorizer(authz),
		WithGitDataClient(gitData),
		WithRouteMapPublisher(routeMap),
	)

	ctx := tenant.WithTenant(context.Background(), "tnt_acme")
	created, err := svc.CreateRepository(ctx, "acme/eng/payments", "usr_alice", "", CreateRepositoryInput{
		Name:        "ledger",
		Description: "Payments ledger",
		Visibility:  RepoVisibilityPrivate,
		InitReadme:  true,
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if created.CoreTenantID != "tnt_acme" || created.CoreRepoID != created.ID {
		t.Fatalf("expected immutable core keys (tnt_acme, %s), got (%q, %q)", created.ID, created.CoreTenantID, created.CoreRepoID)
	}

	// Verify Valkey route map entry matches stravin-core's ValkeyRouteResolver format.
	entry, ok := routeMap.Lookup("acme/eng/payments/ledger")
	if !ok {
		t.Fatalf("expected route:repo:acme/eng/payments/ledger to be published")
	}
	if entry.RootTenantID != "tnt_acme" || entry.RepoID != created.ID || entry.CanonicalPath != "acme/eng/payments/ledger" {
		t.Fatalf("unexpected route map entry: %+v", entry)
	}

	// Verify GitData overview reads using the immutable (root_tenant_id, repo_id) keys.
	overview, err := svc.GetRepoOverview(ctx, "acme/eng/payments", "ledger", "")
	if err != nil {
		t.Fatalf("GetRepoOverview: %v", err)
	}
	if overview.TotalCommits != 1 || !overview.Readme.Present {
		t.Fatalf("expected overview to resolve initialized repo via immutable keys, got %+v", overview)
	}

	// Simulate auth.org.moved event: acme/eng -> acme/platform.
	consumer := NewAuthOrgConsumer(svc, nil)
	movedPayload, _ := json.Marshal(OrgMovedPayload{
		TenantID:    "tnt_acme",
		OrgID:       "org_eng",
		OldFullPath: "acme/eng",
		NewFullPath: "acme/platform",
	})
	envBytes, _ := json.Marshal(events.Envelope{
		EventID:    "evt_move_1",
		EventType:  EventAuthOrgMoved,
		TenantID:   "tnt_acme",
		ActorID:    "usr_alice",
		OccurredAt: time.Now().UTC(),
		Payload:    movedPayload,
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.auth.tnt_acme.org.moved", envBytes); err != nil {
		t.Fatalf("HandleMessage(auth.org.moved): %v", err)
	}

	// Repo catalog moved to acme/platform/payments/ledger, route map republished with SAME immutable Core IDs!
	movedRepo, err := svc.GetRepository(ctx, "acme/platform/payments", "ledger")
	if err != nil {
		t.Fatalf("GetRepository after move: %v", err)
	}
	if movedRepo.CoreTenantID != "tnt_acme" || movedRepo.CoreRepoID != created.ID {
		t.Fatalf("expected immutable Core keys preserved after move, got (%q, %q)", movedRepo.CoreTenantID, movedRepo.CoreRepoID)
	}
	movedEntry, ok := routeMap.Lookup("acme/platform/payments/ledger")
	if !ok {
		t.Fatalf("expected new route map entry for moved repo")
	}
	if movedEntry.RootTenantID != "tnt_acme" || movedEntry.RepoID != created.ID {
		t.Fatalf("unexpected moved route entry: %+v", movedEntry)
	}

	// Overview at the NEW path still reads the exact same Core storage without migration!
	movedOverview, err := svc.GetRepoOverview(ctx, "acme/platform/payments", "ledger", "")
	if err != nil {
		t.Fatalf("GetRepoOverview after move: %v", err)
	}
	if movedOverview.TotalCommits != 1 || !movedOverview.Readme.Present {
		t.Fatalf("expected moved repo overview to read existing Core storage, got %+v", movedOverview)
	}

	// Deleting the repo removes its route map entry.
	authz.SetOrg("tnt_acme", "acme/platform/payments", false, map[string]string{
		"usr_alice": "owner",
	})
	if err := svc.DeleteRepository(ctx, "acme/platform/payments", "ledger", "usr_alice", ""); err != nil {
		t.Fatalf("DeleteRepository: %v", err)
	}
	if _, stillPresent := routeMap.Lookup("acme/platform/payments/ledger"); stillPresent {
		t.Fatalf("expected route map entry to be deleted after DeleteRepository")
	}
}

func TestValkeyRouteMapPublisher_RESP2WireProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var mu sync.Mutex
	kv := make(map[string]string)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					args, err := readTestRESPArray(br)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					cmd := strings.ToUpper(args[0])
					mu.Lock()
					switch cmd {
					case "SET":
						if len(args) >= 3 {
							kv[args[1]] = args[2]
							_, _ = c.Write([]byte("+OK\r\n"))
						}
					case "DEL":
						deleted := 0
						for _, k := range args[1:] {
							if _, ok := kv[k]; ok {
								delete(kv, k)
								deleted++
							}
						}
						_, _ = fmt.Fprintf(c, ":%d\r\n", deleted)
					default:
						_, _ = c.Write([]byte("-ERR unknown\r\n"))
					}
					mu.Unlock()
				}
			}(conn)
		}
	}()

	pub, err := NewValkeyRouteMapPublisher(ValkeyRouteMapConfig{Addr: ln.Addr().String()})
	if err != nil {
		t.Fatalf("NewValkeyRouteMapPublisher: %v", err)
	}
	defer func() { _ = pub.Close() }()

	if err := pub.PublishRepoRoute(context.Background(), "Acme/Eng/API", "tnt_root", "repo_01"); err != nil {
		t.Fatalf("PublishRepoRoute: %v", err)
	}
	mu.Lock()
	raw := kv["route:repo:acme/eng/api"]
	mu.Unlock()
	if raw == "" {
		t.Fatalf("expected route:repo:acme/eng/api in mock valkey")
	}
	var entry RouteMapEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		t.Fatalf("unmarshal valkey payload: %v", err)
	}
	if entry.RootTenantID != "tnt_root" || entry.RepoID != "repo_01" || entry.CanonicalPath != "acme/eng/api" {
		t.Fatalf("unexpected valkey payload: %+v", entry)
	}

	if err := pub.DeleteRepoRoute(context.Background(), "acme/eng/api"); err != nil {
		t.Fatalf("DeleteRepoRoute: %v", err)
	}
	mu.Lock()
	_, stillExists := kv["route:repo:acme/eng/api"]
	mu.Unlock()
	if stillExists {
		t.Fatalf("expected route:repo:acme/eng/api deleted from mock valkey")
	}
}

func readTestRESPArray(br *bufio.Reader) ([]string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "*") {
		return nil, io.EOF
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		lenLine, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSpace(lenLine)
		sz, err := strconv.Atoi(strings.TrimPrefix(lenLine, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}
