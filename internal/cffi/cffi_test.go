//   Copyright 2026 The Tari Project
//   SPDX-License-Identifier: BSD-3-Clause

package cffi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildPublicHandle(t *testing.T) *Handle {
	t.Helper()
	path := filepath.Join("..", "..", "ootle", "testdata", "fixtures", "resolve_public_transfer", "single_key_basic.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		Input struct {
			Intent json.RawMessage `json:"intent"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	h, _, err := BuildUnsigned(esmeraldaByte, string(fx.Input.Intent))
	if err != nil {
		t.Fatalf("BuildUnsigned: %v", err)
	}
	if h == nil || h.ptr == nil {
		t.Fatal("BuildUnsigned returned a nil handle")
	}
	return h
}

func assertCffiCode(t *testing.T, label string, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected *Error(%s), got nil", label, wantCode)
	}
	cerr, ok := err.(*Error)
	if !ok {
		t.Fatalf("%s: expected *Error, got %T: %v", label, err, err)
	}
	if cerr.Code != wantCode {
		t.Fatalf("%s: Code = %q (%s), want %q", label, cerr.Code, cerr.Message, wantCode)
	}
}

// TestNULBytesRejectedWithoutTruncation ensures Go strings containing interior NUL bytes are
// rejected before C.CString can silently truncate them at the FFI boundary.
func TestNULBytesRejectedWithoutTruncation(t *testing.T) {
	validComponent := "component_" + strings.Repeat("22", 32)
	validKey := strings.Repeat("11", 32)

	_, err := ParseAddress(validComponent + "\x00trailing")
	assertCffiCode(t, "ParseAddress with interior NUL", err, "PARSE")

	_, err = DeriveAccountKeyFromSeed(validKey + "\x00trailing")
	assertCffiCode(t, "DeriveAccountKeyFromSeed with interior NUL", err, "PARSE")

	_, err = DeriveAccountAddress(validKey + "\x00trailing")
	assertCffiCode(t, "DeriveAccountAddress with interior NUL", err, "PARSE")

	_, err = FormatIdentityAddress(esmeraldaByte, validKey, validKey, "abcd\x00ef")
	assertCffiCode(t, "FormatIdentityAddress tag with interior NUL", err, "PARSE")

	_, err = FormatIdentityAddress(esmeraldaByte, validKey, validKey, "\x00")
	assertCffiCode(t, "FormatIdentityAddress leading NUL tag", err, "PARSE")

	_, err = AddSignature(esmeraldaByte, `{}`, validKey, validKey+"\x00trailing")
	assertCffiCode(t, "AddSignature signer_secret_hex with interior NUL", err, "KEY")

	_, err = AddSignature(esmeraldaByte, `{}`, validKey+"\x00trailing", validKey)
	assertCffiCode(t, "AddSignature seal_public_key_hex with interior NUL", err, "PARSE")
}

// TestConsumingOpsReleaseHandleOnNULError verifies that consuming handle wrappers invalidate and
// free the input handle even when pre-FFI NUL validation rejects an argument, while borrowing
// UnsignedRecordForCosign leaves the handle intact.
func TestConsumingOpsReleaseHandleOnNULError(t *testing.T) {
	// Borrowing op: handle must remain live after a NUL-rejected argument.
	borrowH := buildPublicHandle(t)
	defer FreeHandle(borrowH)
	_, err := UnsignedRecordForCosign(borrowH, `["`+strings.Repeat("11", 32)+`"]`, "\x00")
	assertCffiCode(t, "UnsignedRecordForCosign NUL mainSigner", err, "PARSE")
	if borrowH.ptr == nil {
		t.Fatal("UnsignedRecordForCosign must borrow (not consume) the handle on error")
	}

	// Consuming public ops: handle must be invalidated (ptr == nil) on pre-FFI error.
	applyH := buildPublicHandle(t)
	next, _, err := ApplyFetchedSubstates(applyH, "[]\x00trailing")
	assertCffiCode(t, "ApplyFetchedSubstates NUL fetched", err, "PARSE")
	if next != nil || applyH.ptr != nil {
		t.Fatal("ApplyFetchedSubstates must consume and invalidate the input handle on error")
	}

	sealH := buildPublicHandle(t)
	_, err = SealAndEncode(sealH, "{}\x00trailing")
	assertCffiCode(t, "SealAndEncode NUL keys", err, "PARSE")
	if sealH.ptr != nil {
		t.Fatal("SealAndEncode must consume and invalidate the input handle on error")
	}

	cosignH := buildPublicHandle(t)
	_, err = SealAndEncodeWithAuth(cosignH, `{}`, `[]`, strings.Repeat("11", 32)+"\x00trailing")
	assertCffiCode(t, "SealAndEncodeWithAuth NUL mainSigner", err, "PARSE")
	if cosignH.ptr != nil {
		t.Fatal("SealAndEncodeWithAuth must consume and invalidate the input handle on error")
	}

	// Consuming stealth ops: stealth handle must also be invalidated on pre-FFI error.
	stealthApplyH := buildRevealedStealthHandle(t)
	sNext, _, err := ApplyFetchedSubstatesStealth(stealthApplyH, esmeraldaByte, "[]\x00trailing", "[]", "{}")
	assertCffiCode(t, "ApplyFetchedSubstatesStealth NUL fetched", err, "PARSE")
	if sNext != nil || stealthApplyH.ptr != nil {
		t.Fatal("ApplyFetchedSubstatesStealth must consume and invalidate the stealth handle on error")
	}

	stealthSealH := buildRevealedStealthHandle(t)
	_, err = SealAndEncodeStealthTransfer(stealthSealH, esmeraldaByte, "{}\x00trailing")
	assertCffiCode(t, "SealAndEncodeStealthTransfer NUL keys", err, "PARSE")
	if stealthSealH.ptr != nil {
		t.Fatal("SealAndEncodeStealthTransfer must consume and invalidate the stealth handle on error")
	}
}
