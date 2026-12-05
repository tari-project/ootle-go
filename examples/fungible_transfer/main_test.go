package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func loadTransferFixtureJSON(t *testing.T, rel string) []byte {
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
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "parse_finalized_result/accept.json"), &acceptFx); err != nil {
		t.Fatalf("unmarshal accept fixture: %v", err)
	}

	var resolveFx struct {
		Input struct {
			ResourceAddress string `json:"-"`
			Intent          struct {
				ResourceAddress string `json:"resource_address"`
			} `json:"intent"`
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				Version       uint64          `json:"version"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "resolve_public_transfer/single_key_basic.json"), &resolveFx); err != nil {
		t.Fatalf("unmarshal resolve fixture: %v", err)
	}
	acctComponentCBOR := resolveFx.Input.Fetched[0].SubstateValue
	vaultID := resolveFx.Input.Fetched[1].SubstateID
	vaultCBOR := resolveFx.Input.Fetched[1].SubstateValue

	var faucetFx struct {
		Input struct {
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "generic_build/faucet_claim.json"), &faucetFx); err != nil {
		t.Fatalf("unmarshal faucet fixture: %v", err)
	}
	faucetCompID := faucetFx.Input.Fetched[0].SubstateID
	faucetCompCBOR := faucetFx.Input.Fetched[0].SubstateValue
	faucetVaultID := faucetFx.Input.Fetched[1].SubstateID
	faucetVaultCBOR := faucetFx.Input.Fetched[1].SubstateValue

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
				case id == faucetCompID:
					subs[id] = map[string]any{"version": 0, "value": faucetCompCBOR}
				case id == faucetVaultID:
					subs[id] = map[string]any{"version": 0, "value": faucetVaultCBOR}
				case id == vaultID:
					subs[id] = map[string]any{"version": 0, "value": vaultCBOR}
				case strings.HasPrefix(id, "component_"):
					subs[id] = map[string]any{"version": 0, "value": acctComponentCBOR}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"substates": subs})
		case r.Method == http.MethodPost && r.URL.Path == "/transactions/dry-run":
			// A dry-run response whose result variant is still "Pending" (no outcome yet).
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

	t.Setenv("OOTLE_INDEXER_URL", srv.URL)
	t.Setenv("OOTLE_NETWORK", "esmeralda")
	t.Setenv("OOTLE_TARI_RESOURCE", resolveFx.Input.Intent.ResourceAddress)

	err := Run(context.Background())
	if err == nil {
		t.Fatal("expected error when dry-run returns Pending")
	}
	if !strings.Contains(err.Error(), "still pending") {
		t.Fatalf("pending dry-run error = %q, want it to report still pending rather than <nil>", err.Error())
	}
}

func TestRun_AppliesDryRunEstimatedFeeAboveInitialFloor(t *testing.T) {
	var acceptFx struct {
		Input struct {
			RawResult json.RawMessage `json:"raw_result"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "parse_finalized_result/accept.json"), &acceptFx); err != nil {
		t.Fatalf("unmarshal accept fixture: %v", err)
	}

	var dryRunFx struct {
		Input struct {
			RawResult json.RawMessage `json:"raw_result"`
		} `json:"input"`
		Expected struct {
			Parsed struct {
				EstimatedFee uint64 `json:"estimated_fee"`
			} `json:"parsed"`
		} `json:"expected"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "parse_finalized_result/dry_run.json"), &dryRunFx); err != nil {
		t.Fatalf("unmarshal dry_run fixture: %v", err)
	}
	wantFee := dryRunFx.Expected.Parsed.EstimatedFee
	if wantFee <= 3000 {
		t.Fatalf("fixture estimated_fee = %d, expected > 3000", wantFee)
	}

	var resolveFx struct {
		Input struct {
			Intent struct {
				ResourceAddress string `json:"resource_address"`
			} `json:"intent"`
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "resolve_public_transfer/single_key_basic.json"), &resolveFx); err != nil {
		t.Fatalf("unmarshal resolve fixture: %v", err)
	}
	acctComponentCBOR := resolveFx.Input.Fetched[0].SubstateValue
	vaultID := resolveFx.Input.Fetched[1].SubstateID
	vaultCBOR := resolveFx.Input.Fetched[1].SubstateValue

	var faucetFx struct {
		Input struct {
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadTransferFixtureJSON(t, "generic_build/faucet_claim.json"), &faucetFx); err != nil {
		t.Fatalf("unmarshal faucet fixture: %v", err)
	}
	faucetCompID := faucetFx.Input.Fetched[0].SubstateID
	faucetCompCBOR := faucetFx.Input.Fetched[0].SubstateValue
	faucetVaultID := faucetFx.Input.Fetched[1].SubstateID
	faucetVaultCBOR := faucetFx.Input.Fetched[1].SubstateValue

	var mu sync.Mutex
	var submitted [][]byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/epoch-manager/stats":
			_, _ = w.Write([]byte(`{"current_epoch":10}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/substates/component_"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": 0,
				"state":   map[string]any{"up": map[string]any{"substate": acctComponentCBOR}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/substates/fetch":
			var req struct {
				Requests []string `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			subs := make(map[string]any, len(req.Requests))
			for _, id := range req.Requests {
				switch {
				case id == faucetCompID:
					subs[id] = map[string]any{"version": 0, "value": faucetCompCBOR}
				case id == faucetVaultID:
					subs[id] = map[string]any{"version": 0, "value": faucetVaultCBOR}
				case id == vaultID:
					subs[id] = map[string]any{"version": 0, "value": vaultCBOR}
				case strings.HasPrefix(id, "component_"):
					subs[id] = map[string]any{"version": 0, "value": acctComponentCBOR}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"substates": subs})
		case r.Method == http.MethodPost && r.URL.Path == "/transactions/dry-run":
			_, _ = w.Write(dryRunFx.Input.RawResult)
		case r.Method == http.MethodPost && r.URL.Path == "/transactions":
			var req struct {
				Transaction string `json:"transaction"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			dec, err := base64.StdEncoding.DecodeString(req.Transaction)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			submitted = append(submitted, dec)
			idx := len(submitted)
			mu.Unlock()
			if idx == 2 {
				// Stop right after capturing the real transfer submission (before post-commit vault delta math).
				http.Error(w, "captured real transfer", http.StatusTeapot)
				return
			}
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

	t.Setenv("OOTLE_INDEXER_URL", srv.URL)
	t.Setenv("OOTLE_NETWORK", "esmeralda")
	t.Setenv("OOTLE_TARI_RESOURCE", resolveFx.Input.Intent.ResourceAddress)

	_ = Run(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(submitted) != 2 {
		t.Fatalf("submitted %d transactions, want 2 (faucet + transfer)", len(submitted))
	}

	// CBOR uint64 encoding for wantFee (> 2^32): 0x1b followed by 8 big-endian bytes.
	cborFee := make([]byte, 9)
	cborFee[0] = 0x1b
	binary.BigEndian.PutUint64(cborFee[1:], wantFee)
	if !bytes.Contains(submitted[1], cborFee) {
		t.Fatalf("real transfer submission ignored dry-run estimated fee %d (kept initial hardcoded 3000 fee)", wantFee)
	}
}
