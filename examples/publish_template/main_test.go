package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadPublishFixtureJSON(t *testing.T, rel string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "ootle", "testdata", "fixtures", rel)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", p, err)
	}
	return raw
}

func TestRun_PendingDryRunReportsPending(t *testing.T) {
	var acceptFx struct {
		Input struct {
			RawResult json.RawMessage `json:"raw_result"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadPublishFixtureJSON(t, "parse_finalized_result/accept.json"), &acceptFx); err != nil {
		t.Fatalf("unmarshal accept fixture: %v", err)
	}

	var faucetFx struct {
		Input struct {
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadPublishFixtureJSON(t, "generic_build/faucet_claim.json"), &faucetFx); err != nil {
		t.Fatalf("unmarshal faucet fixture: %v", err)
	}
	acctComponentCBOR := faucetFx.Input.Fetched[0].SubstateValue
	tariVaultID := faucetFx.Input.Fetched[1].SubstateID
	tariVaultCBOR := faucetFx.Input.Fetched[1].SubstateValue

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/epoch-manager/stats":
			_, _ = w.Write([]byte(`{"current_epoch":10}`))
		case r.Method == http.MethodPost && r.URL.Path == "/substates/fetch":
			var req struct {
				Requests []string `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			subs := make(map[string]any, len(req.Requests))
			for _, id := range req.Requests {
				switch {
				case id == tariVaultID:
					subs[id] = map[string]any{"version": 0, "value": tariVaultCBOR}
				case strings.HasPrefix(id, "component_"):
					subs[id] = map[string]any{"version": 0, "value": acctComponentCBOR}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"substates": subs})
		case r.Method == http.MethodPost && r.URL.Path == "/transactions/dry-run":
			_, _ = w.Write([]byte(`"Pending"`))
		case r.Method == http.MethodPost && r.URL.Path == "/transactions":
			_ = json.NewEncoder(w).Encode(map[string]string{"transaction_id": strings.Repeat("51", 32)})
		case r.Method == http.MethodGet && r.URL.Path == "/events":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/result"):
			_ = json.NewEncoder(w).Encode(map[string]any{"result": acceptFx.Input.RawResult})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	wasmPath := filepath.Join(t.TempDir(), "counter.wasm")
	if err := os.WriteFile(wasmPath, []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}, 0o600); err != nil {
		t.Fatalf("write temp wasm: %v", err)
	}

	t.Setenv("OOTLE_INDEXER_URL", srv.URL)
	t.Setenv("OOTLE_NETWORK", "esmeralda")
	t.Setenv("OOTLE_TEMPLATE_WASM", wasmPath)

	err := Run(context.Background())
	if err == nil {
		t.Fatal("expected error when dry-run publish returns Pending")
	}
	if !strings.Contains(err.Error(), "still pending") {
		t.Fatalf("pending dry-run publish error = %q, want it to report still pending rather than <nil>", err.Error())
	}
}
