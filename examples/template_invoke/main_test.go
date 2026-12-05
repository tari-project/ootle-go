package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func loadFixtureJSON(t *testing.T, rel string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "ootle", "testdata", "fixtures", rel)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", p, err)
	}
	return raw
}

func TestRun_InstantiateUsesSenderViewPublicKeyNotZeroIdentity(t *testing.T) {
	var acceptFx struct {
		Input struct {
			RawResult json.RawMessage `json:"raw_result"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadFixtureJSON(t, "parse_finalized_result/accept.json"), &acceptFx); err != nil {
		t.Fatalf("unmarshal accept fixture: %v", err)
	}

	var faucetFx struct {
		Input struct {
			Fetched []struct {
				SubstateID    string          `json:"substate_id"`
				Version       uint64          `json:"version"`
				SubstateValue json.RawMessage `json:"substate_value"`
			} `json:"fetched"`
		} `json:"input"`
	}
	if err := json.Unmarshal(loadFixtureJSON(t, "generic_build/faucet_claim.json"), &faucetFx); err != nil {
		t.Fatalf("unmarshal faucet fixture: %v", err)
	}
	acctComponentCBOR := faucetFx.Input.Fetched[0].SubstateValue
	tariVaultID := faucetFx.Input.Fetched[1].SubstateID
	tariVaultCBOR := faucetFx.Input.Fetched[1].SubstateValue

	var mu sync.Mutex
	var submittedEnvelopes [][]byte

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
			submittedEnvelopes = append(submittedEnvelopes, dec)
			n := len(submittedEnvelopes)
			mu.Unlock()
			txID := strings.Repeat("51", 31) + string([]byte{'0' + byte(n), '0'})
			_ = json.NewEncoder(w).Encode(map[string]string{"transaction_id": txID})
		case r.Method == http.MethodGet && r.URL.Path == "/events":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/result"):
			_ = json.NewEncoder(w).Encode(map[string]any{"result": acceptFx.Input.RawResult})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmpl := "template_" + strings.Repeat("ab", 32)
	t.Setenv("OOTLE_INDEXER_URL", srv.URL)
	t.Setenv("OOTLE_NETWORK", "esmeralda")
	t.Setenv("OOTLE_STABLECOIN_TEMPLATE", tmpl)
	t.Setenv("OOTLE_STABLECOIN_COMPONENT", "")

	if err := Run(context.Background()); err != nil {
		t.Fatalf("template_invoke Run failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(submittedEnvelopes) != 3 {
		t.Fatalf("submitted %d transactions, want 3 (faucet, instantiate, total_supply)", len(submittedEnvelopes))
	}

	// Envelope #2 is the instantiate CallFunction transaction. CBOR encodes a 32-byte slice as
	// major-type 2 length 32 (0x58, 0x20) followed by the 32 raw bytes. Passing a 32-byte all-zero
	// slice embeds the Ristretto identity point instead of sender.View.ViewPublicKey.
	zeroBytesArg := append([]byte{0x58, 0x20}, make([]byte, 32)...)
	if bytes.Contains(submittedEnvelopes[1], zeroBytesArg) {
		t.Fatal("instantiate transaction encoded an all-zero 32-byte Ristretto identity view_key instead of sender.View.ViewPublicKey")
	}
}
