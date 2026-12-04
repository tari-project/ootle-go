package ootle

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/tari-project/ootle-go/internal/cffi"
)

// Authorization is one co-signer's authorization over an unsigned transaction: the signer's public
// key and the sr25519 signature, both lowercase hex (no 0x). It carries no secret material. Party B
// produces it with AddSignature; party A attaches it via CosignSealer.SealWithAuth. Mirrors the core's
// Authorization shape.
type Authorization struct {
	PublicKey string `json:"public_key"`
	Signature string `json:"signature"`
}

// AddSignature is PARTY B's step in the co-sign hand-off: authorize party A's unsigned-transaction
// record, committing to A's seal public key and the record's authorizer set (so the signature binds to
// the exact tx A will seal). A signer whose key is not one of the record's authorizers is "INVALID". The
// production (random-nonce) sr25519 signature stays in the core; the host only marshals JSON.
//
// unsignedRecordJSON is the UnsignedTransactionRecord JSON A shipped (from
// CosignSealer.UnsignedRecord). sealPublicKeyHex is A's seal public key (lowercase hex). signerSecretHex
// is B's secret key (lowercase hex) — it is transient and the host is responsible for protecting it.
//
// Bad signer-secret hex is a "KEY" error; bad seal-pk hex is "PARSE". network is validated but does not
// affect the signing message (the record carries the network).
func AddSignature(network Network, unsignedRecordJSON, sealPublicKeyHex, signerSecretHex string) (Authorization, error) {
	var out Authorization
	netByte, ok := network.ByteValue()
	if !ok {
		return out, &Error{Code: "VALIDATION", Message: fmt.Sprintf("unknown network %q", network)}
	}
	dataJSON, cerr := cffi.AddSignature(netByte, unsignedRecordJSON, sealPublicKeyHex, signerSecretHex)
	if cerr != nil {
		return out, fromCffiError(cerr)
	}
	var wrap struct {
		Authorization Authorization `json:"authorization"`
	}
	if err := json.Unmarshal([]byte(dataJSON), &wrap); err != nil {
		return out, &Error{Code: "ENCODING", Message: fmt.Sprintf("unmarshal authorization: %v", err)}
	}
	return wrap.Authorization, nil
}

// CosignSealer is PARTY A's in-progress co-sign transaction: a fully-resolved partial held open between
// shipping the unsigned record (UnsignedRecord) and attaching the collected authorizations + sealing
// (SealWithAuth). It owns the opaque core handle; the caller MUST call exactly one of SealWithAuth or
// Close to release it (the seal call consumes it).
//
// CosignSealer is NOT safe for concurrent use.
type CosignSealer struct {
	handle     *cffi.Handle
	network    Network
	netByte    uint8
	mainSigner string
}

// PrepareCosign is PARTY A's step 1: build + resolve a public transfer to a fully-resolved partial,
// ready to ship to co-signers and seal. It drives the same two-phase resolution loop as
// SendPublicTransfer (build → fetch → apply, repeated on NeedMore up to the round cap), then returns a
// CosignSealer holding the resolved handle. The caller must seal it (SealWithAuth[Production]) or Close
// it.
//
// The intent's Inputs must be empty (the resolved path), exactly as SendPublicTransfer requires.
func (c *Client) PrepareCosign(ctx context.Context, intent PublicTransferIntent) (*CosignSealer, error) {
	if c == nil || c.transport == nil {
		return nil, &Error{Code: "INVALID", Message: "PrepareCosign requires a non-nil Client and Transport"}
	}
	network := c.network
	netByte, nErr := resolveNetworkByte(network)
	if nErr != nil {
		return nil, nErr
	}
	if len(intent.Inputs) != 0 {
		return nil, &Error{
			Code:    "VALIDATION",
			Message: "PrepareCosign requires an empty intent.Inputs (the resolved path)",
		}
	}
	// max_epoch is mandatory in the core intent; settle an unpinned one before the build so the
	// co-signers all commit to the same window.
	if intent.MaxEpoch, nErr = c.settleMaxEpoch(ctx, intent.MaxEpoch, derefEpoch(intent.MinEpoch)); nErr != nil {
		return nil, nErr
	}
	intentJSON, mErr := intent.marshalJSON()
	if mErr != nil {
		return nil, &Error{Code: "ENCODING", Message: fmt.Sprintf("marshal intent: %v", mErr)}
	}

	handle, wantListJSON, cErr := cffi.BuildUnsigned(netByte, string(intentJSON))
	if cErr != nil {
		return nil, fromCffiError(cErr)
	}
	// Free the live handle on any error path below; on success the CosignSealer owns it.
	ok := false
	defer func() {
		if !ok {
			cffi.FreeHandle(handle)
		}
	}()

	if rErr := c.resolveInputs(ctx, &handle, wantListJSON); rErr != nil {
		return nil, rErr
	}

	ok = true // the sealer owns the handle now.
	return &CosignSealer{handle: handle, network: network, netByte: netByte}, nil
}

// SetMainSigner names the co-signer the transaction acts as wherever it needs a single signer
// (OwnerRule::OwnedBySigner, the default owner of new components and resources, and
// transaction_signer_public_key in templates). publicKeyHex is that co-signer's account public key
// (lowercase hex); "" (the default) declares no main signer. The main signer must be one of the
// authorizations passed to SealWithAuth, else the seal fails with an "INVALID" error.
//
// Call it before UnsignedRecord: the record commits to the main signer, so every co-signer signs over
// it, and SealWithAuth seals with the same value. The main signer must also be one of the authorizers
// passed to UnsignedRecord ("INVALID" otherwise). Changing it after the record has been shipped makes
// the collected authorizations fail to verify ("VALIDATION").
func (s *CosignSealer) SetMainSigner(publicKeyHex string) {
	if s != nil {
		s.mainSigner = publicKeyHex
	}
}

// UnsignedRecord returns the serializable unsigned-transaction record A ships to co-signers (party B's
// AddSignature input). It BORROWS the handle (does not consume it), so A can ship the record and still
// seal afterwards. An unresolved partial is a "RESOLUTION" error (PrepareCosign always returns a
// resolved one, so this is a safety guard). The record declares the main signer set with
// SetMainSigner (none by default).
//
// authorizers are the account public keys (lowercase hex) of every co-signer that will authorize the
// transaction. Each authorization signs over the whole set, so it is fixed here, before anyone signs:
// SealWithAuth then needs exactly one authorization from each key, and AddSignature refuses a signer
// outside the set ("INVALID"). Adding a co-signer later means shipping a new record and collecting
// every authorization again. An empty set is "INVALID"; a repeated key counts once.
func (s *CosignSealer) UnsignedRecord(authorizers []string) (string, error) {
	if s == nil || s.handle == nil {
		return "", &Error{Code: "INTERNAL", Message: "UnsignedRecord called on a closed/consumed CosignSealer"}
	}
	if authorizers == nil {
		authorizers = []string{}
	}
	authorizersJSON, err := json.Marshal(authorizers)
	if err != nil {
		return "", &Error{Code: "ENCODING", Message: fmt.Sprintf("marshal authorizers: %v", err)}
	}
	recordJSON, cerr := cffi.UnsignedRecordForCosign(s.handle, string(authorizersJSON), s.mainSigner)
	if cerr != nil {
		return "", fromCffiError(cerr)
	}
	return recordJSON, nil
}

// SealWithAuth is PARTY A's final step and the supported offline/HSM co-sign seal: attach the collected
// authorizations and seal (random-nonce) into the submit-ready encoded transaction. keys is just the
// account secret. authorizations must hold one authorization from each key of the record's
// authorizer set (any order); one missing, or one signed over a different set, is "VALIDATION". It
// CONSUMES the sealer (the handle is released); do not reuse it. An empty
// authorizations slice seals as a plain single-key transfer, with the seal signer as the main signer
// (SetMainSigner must then be unset). With authorizations it declares the SetMainSigner key, or no
// main signer when unset.
func (s *CosignSealer) SealWithAuth(keys PublicTransferKeys, authorizations []Authorization) (EncodedPublicTransfer, error) {
	var out EncodedPublicTransfer
	if s == nil || s.handle == nil {
		return out, &Error{Code: "INTERNAL", Message: "SealWithAuth called on a closed/consumed CosignSealer"}
	}
	h := s.handle
	s.handle = nil // the seal consumes it on every path below.
	keysJSON, err := json.Marshal(keys)
	if err != nil {
		cffi.FreeHandle(h)
		return out, &Error{Code: "ENCODING", Message: fmt.Sprintf("marshal keys: %v", err)}
	}
	if authorizations == nil {
		authorizations = []Authorization{}
	}
	authsJSON, err := json.Marshal(authorizations)
	if err != nil {
		cffi.FreeHandle(h)
		return out, &Error{Code: "ENCODING", Message: fmt.Sprintf("marshal authorizations: %v", err)}
	}
	encodedJSON, cerr := cffi.SealAndEncodeWithAuth(h, string(keysJSON), string(authsJSON), s.mainSigner)
	if cerr != nil {
		return out, fromCffiError(cerr)
	}
	if uerr := json.Unmarshal([]byte(encodedJSON), &out); uerr != nil {
		return out, &Error{Code: "ENCODING", Message: fmt.Sprintf("unmarshal encoded transfer: %v", uerr)}
	}
	return out, nil
}

// Close releases the sealer's handle without sealing (for the abandon path). Null-safe and idempotent;
// a no-op once a Seal call has consumed the handle.
func (s *CosignSealer) Close() {
	if s == nil || s.handle == nil {
		return
	}
	cffi.FreeHandle(s.handle)
	s.handle = nil
}
