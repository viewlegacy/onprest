//go:build integration

package it

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/viewlegacy/onprest/internal/ws"
)

func startReverseProxy(t *testing.T, target string, forwardedFor string) *httptest.Server {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	originalDirector := proxy.Director
	proxy.Director = func(r *http.Request) {
		originalDirector(r)
		r.Header.Set("X-Forwarded-For", forwardedFor)
	}
	return httptest.NewServer(proxy)
}

func readAgentRequest(t *testing.T, conn *ws.Conn, capability string, clientResults ...<-chan []byte) protocolRequest {
	t.Helper()
	msg := readManualAgentFrame(t, conn, clientResults...)
	var req protocolRequest
	if err := json.Unmarshal(msg, &req); err != nil {
		t.Fatalf("decode agent request: %v; msg=%s", err, string(msg))
	}
	if req.Capability != capability {
		t.Fatalf("capability=%q, want %q", req.Capability, capability)
	}
	return req
}

type protocolRequest struct {
	ID         string         `json:"id"`
	Capability string         `json:"capability"`
	Params     map[string]any `json:"params"`
}

func getStatusWithAPIKey(t *testing.T, url, apiKey string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}
