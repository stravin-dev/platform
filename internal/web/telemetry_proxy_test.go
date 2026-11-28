package web_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"stravin.dev/platform/internal/web"
)

func TestTelemetryTracesProxy_ValidJSONForward(t *testing.T) {
	var (
		mu          sync.Mutex
		gotMethod   string
		gotCT       string
		gotBody     []byte
		gotRequests int
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		gotBody = body
		gotRequests++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"partialSuccess":{}}`))
	}))
	t.Cleanup(collector.Close)

	h, err := web.NewHandler(web.Config{
		AllowedOrigins:        []string{"http://localhost:8080"},
		OTLPTracesUpstreamURL: collector.URL + "/v1/traces",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	payload := `{"resourceSpans":[{"scopeSpans":[]}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", strings.NewReader(payload))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if gotRequests != 1 {
		t.Fatalf("upstream requests = %d, want 1", gotRequests)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("upstream method = %q, want POST", gotMethod)
	}
	if gotCT != "application/json" {
		t.Fatalf("upstream content-type = %q, want application/json", gotCT)
	}
	if string(gotBody) != payload {
		t.Fatalf("upstream body = %q, want %q", string(gotBody), payload)
	}
}

func TestTelemetryTracesProxy_ValidProtobufForward(t *testing.T) {
	var (
		mu      sync.Mutex
		gotCT   string
		gotBody []byte
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotCT = r.Header.Get("Content-Type")
		gotBody = body
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(collector.Close)

	h, err := web.NewHandler(web.Config{
		AllowedOrigins:        []string{"http://localhost:8080"},
		OTLPTracesUpstreamURL: collector.URL + "/v1/traces",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	payload := []byte{0x0a, 0x02, 0x08, 0x01}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", bytes.NewReader(payload))
	req.Header.Set("Referer", "http://localhost:8080/review")
	req.Header.Set("Content-Type", "application/x-protobuf")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusAccepted, rr.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if gotCT != "application/x-protobuf" {
		t.Fatalf("upstream content-type = %q, want application/x-protobuf", gotCT)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("upstream body = %x, want %x", gotBody, payload)
	}
}

func TestTelemetryTracesProxy_OversizedBodyReturns413(t *testing.T) {
	collectorCalled := false
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		collectorCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(collector.Close)

	h, err := web.NewHandler(web.Config{
		AllowedOrigins:        []string{"http://localhost:8080"},
		OTLPTracesUpstreamURL: collector.URL + "/v1/traces",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	oversized := bytes.Repeat([]byte("a"), int(web.DefaultMaxTelemetryBodyBytes)+1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", bytes.NewReader(oversized))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusRequestEntityTooLarge, rr.Body.String())
	}
	if collectorCalled {
		t.Fatalf("expected oversized payload not to reach upstream collector")
	}
}

func TestTelemetryTracesProxy_BadOriginReturns403(t *testing.T) {
	h, err := web.NewHandler(web.Config{
		AllowedOrigins: []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	cases := []struct {
		name    string
		origin  string
		referer string
	}{
		{name: "disallowed origin", origin: "https://evil.example"},
		{name: "malformed origin", origin: "not-a-url"},
		{name: "disallowed referer", referer: "https://evil.example/page"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", strings.NewReader(`{}`))
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				req.Header.Set("Referer", tc.referer)
			}
			req.Header.Set("Content-Type", "application/json")

			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusForbidden, rr.Body.String())
			}
		})
	}
}

func TestTelemetryTracesProxy_UnsupportedContentTypeReturns415(t *testing.T) {
	h, err := web.NewHandler(web.Config{
		AllowedOrigins: []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", strings.NewReader("plain"))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "text/plain")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusUnsupportedMediaType, rr.Body.String())
	}
}

func TestTelemetryTracesProxy_UnconfiguredUpstreamReturns202NoOp(t *testing.T) {
	h, err := web.NewHandler(web.Config{
		AllowedOrigins: []string{"http://localhost:8080"},
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", strings.NewReader(`{"resourceSpans":[]}`))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusAccepted, rr.Body.String())
	}
}

func TestTelemetryTracesProxy_UpstreamErrorDoesNotLeakDetails(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal collector panic: secret-stack-trace /etc/otel/config.yaml"))
	}))
	t.Cleanup(collector.Close)

	h, err := web.NewHandler(web.Config{
		AllowedOrigins:        []string{"http://localhost:8080"},
		OTLPTracesUpstreamURL: collector.URL + "/v1/traces",
	})
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry/traces", strings.NewReader(`{"resourceSpans":[]}`))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusBadGateway, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "secret-stack-trace") || strings.Contains(rr.Body.String(), "config.yaml") {
		t.Fatalf("response leaked upstream error details: %s", rr.Body.String())
	}
}
