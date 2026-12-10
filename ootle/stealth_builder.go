package ootle

import "fmt"

// This file adds a fluent surface over the confidential (stealth) send path. It only
// composes the existing StealthOutputSpec / StealthTransferIntent shapes — all stealth crypto
// stays in the core. The one host-side check is an input-validation guard: Intent validates
// the revealed-balance bucket before the core call so a mismatch is an early typed error
// instead of a cryptic core failure. The guard rejects bad input; it never computes a balance.

// NewStealthOutput builds a confidential output to a recipient, defaulting PayTo to the
// privacy-preserving stealth one-time key. Chain the With* options for the rarer fields.
func NewStealthOutput(destAccountPK, destViewPK string, amount uint64, resource string) StealthOutputSpec {
	return StealthOutputSpec{
		DestinationAccountPublicKey: destAccountPK,
		DestinationViewPublicKey:    destViewPK,
		Amount:                      amount,
		ResourceAddress:             resource,
		PayTo:                       PayToStealthPublicKey,
	}
}

// WithRevealed sets the per-output revealed (plaintext) deposit, in µTari. The per-output
// revealed amounts must reconcile with the transfer's revealed-output total (the builder
// validates this in Intent).
func (o StealthOutputSpec) WithRevealed(amount uint64) StealthOutputSpec {
	o.RevealedAmount = U128FromUint64(amount)
	return o
}

// WithRevealedU128 sets the full 128-bit per-output revealed (plaintext) deposit, in µTari.
func (o StealthOutputSpec) WithRevealedU128(amount U128) StealthOutputSpec {
	o.RevealedAmount = amount
	return o
}

// WithMemo attaches an optional encrypted memo.
func (o StealthOutputSpec) WithMemo(m *StealthMemo) StealthOutputSpec {
	o.Memo = m
	return o
}

// WithResourceViewKey sets the resource view key (lowercase hex) that drives the
// viewable-balance proof.
func (o StealthOutputSpec) WithResourceViewKey(hex string) StealthOutputSpec {
	o.ResourceViewKey = &hex
	return o
}

// WithUtxoTag sets the optional 4-byte UTXO tag (lowercase hex, 8 chars).
func (o StealthOutputSpec) WithUtxoTag(hex string) StealthOutputSpec {
	o.UtxoTag = &hex
	return o
}

// WithMinimumValuePromise sets the minimum value promise (range-proof lower bound), in µTari.
func (o StealthOutputSpec) WithMinimumValuePromise(amount uint64) StealthOutputSpec {
	o.MinimumValuePromise = amount
	return o
}

// WithPayTo overrides the spend condition (e.g. PayToAccessRuleAllowAll). The escape hatch
// off the stealth-key default NewStealthOutput sets.
func (o StealthOutputSpec) WithPayTo(p StealthPayTo) StealthOutputSpec {
	o.PayTo = p
	return o
}

// StealthTransferBuilder assembles a StealthTransferIntent through a fluent chain instead of a
// bare struct literal. It tracks the revealed input/output running sums as outputs and
// revealed buckets are added, and leaves Inputs resolved through the explicit spend list (a
// confidential transfer names the UTXOs it spends; the driver still fetches their substates).
type StealthTransferBuilder struct {
	from               string
	resource           string
	fee                uint64
	inputs             []StealthTransferInput
	inputResources     []string
	outputs            []StealthOutputSpec
	revealedInput      U128
	revealedOutput     U128
	revealedOverflow   bool
	payFeeFromRevealed bool
	minEpoch           *uint64
	maxEpoch           uint64
	dryRun             bool
}

// NewStealthTransfer starts a confidential-transfer builder funded from fromAccount
// (component_<hex>) over the given resource (resource_<hex>).
func NewStealthTransfer(fromAccount, resource string) *StealthTransferBuilder {
	return &StealthTransferBuilder{from: fromAccount, resource: resource}
}

// Fee sets the fee to pay, in µTari.
func (b *StealthTransferBuilder) Fee(microTari uint64) *StealthTransferBuilder {
	b.fee = microTari
	return b
}

// SpendRevealedInput adds amount (µTari) to the revealed-input bucket — the plaintext value
// drawn from the from-account's revealed vault to fund the transfer.
func (b *StealthTransferBuilder) SpendRevealedInput(amount uint64) *StealthTransferBuilder {
	b.revealedInput = b.addRevealed(b.revealedInput, amount)
	return b
}

// SpendRevealedInputU128 adds a full 128-bit amount (µTari) to the revealed-input bucket.
func (b *StealthTransferBuilder) SpendRevealedInputU128(amount U128) *StealthTransferBuilder {
	b.revealedInput = b.addRevealedU128(b.revealedInput, amount)
	return b
}

// SpendUTXO adds a confidential input, pulling the commitment from the decoded UTXO. The
// caller supplies their own key context — owner account public key, spend secret, and the
// canonical substate id (utxo_<resource>_<commitment>) to fetch — since the host derives no
// ids.
func (b *StealthTransferBuilder) SpendUTXO(utxo InboundStealthOutput, ownerAccountPK, spendSecret, substateID string) *StealthTransferBuilder {
	b.inputs = append(b.inputs, StealthTransferInput{
		Commitment:            utxo.Commitment,
		OwnerAccountPublicKey: ownerAccountPK,
		SpendSecret:           spendSecret,
		UtxoSubstateID:        substateID,
	})
	b.inputResources = append(b.inputResources, utxo.ResourceAddress)
	return b
}

// ToStealthOutput appends a pure confidential output (no revealed deposit) to a recipient. For
// a per-output revealed deposit use ToOutput(NewStealthOutput(...).WithRevealed(n)).
func (b *StealthTransferBuilder) ToStealthOutput(destAccountPK, destViewPK string, amount uint64) *StealthTransferBuilder {
	return b.ToOutput(NewStealthOutput(destAccountPK, destViewPK, amount, b.resource))
}

// ToOutput appends a fully-formed output spec (e.g. one carrying a memo or a per-output
// revealed deposit). When the spec carries a per-output RevealedAmount, declare the matching
// intent-level total with ToRevealedOutput; Intent validates the two reconcile.
func (b *StealthTransferBuilder) ToOutput(spec StealthOutputSpec) *StealthTransferBuilder {
	b.outputs = append(b.outputs, spec)
	return b
}

// ToRevealedOutput adds amount (µTari) to the revealed-output bucket (e.g. change back to
// self). It declares the intent-level revealed-output total; per-output WithRevealed deposits
// must reconcile with it (the builder validates this in Intent).
func (b *StealthTransferBuilder) ToRevealedOutput(amount uint64) *StealthTransferBuilder {
	b.revealedOutput = b.addRevealed(b.revealedOutput, amount)
	return b
}

// ToRevealedOutputU128 adds a full 128-bit amount (µTari) to the revealed-output bucket.
func (b *StealthTransferBuilder) ToRevealedOutputU128(amount U128) *StealthTransferBuilder {
	b.revealedOutput = b.addRevealedU128(b.revealedOutput, amount)
	return b
}

// addRevealed adds amount to a revealed bucket, recording an overflow for Intent to report.
func (b *StealthTransferBuilder) addRevealed(bucket U128, amount uint64) U128 {
	return b.addRevealedU128(bucket, U128FromUint64(amount))
}

func (b *StealthTransferBuilder) addRevealedU128(bucket U128, amount U128) U128 {
	sum, overflow := bucket.add(amount)
	b.revealedOverflow = b.revealedOverflow || overflow
	return sum
}

// PayFeeFromRevealed forces the account key to seal so the fee is paid from the from-account's
// revealed vault. Required for a pure confidential-input spend (no revealed input), where the
// account would otherwise never sign and the engine would deny the fee.
func (b *StealthTransferBuilder) PayFeeFromRevealed() *StealthTransferBuilder {
	b.payFeeFromRevealed = true
	return b
}

// MinEpoch sets the earliest epoch this transfer is valid in.
func (b *StealthTransferBuilder) MinEpoch(epoch uint64) *StealthTransferBuilder {
	b.minEpoch = &epoch
	return b
}

// MaxEpoch pins the last epoch this transfer may be sequenced in. Optional: left unset, the
// driver settles it from the indexer's current epoch (current + DefaultValidityEpochs).
func (b *StealthTransferBuilder) MaxEpoch(epoch uint64) *StealthTransferBuilder {
	b.maxEpoch = epoch
	return b
}

// DryRun marks the transfer as a dry run (fee estimation without committing).
func (b *StealthTransferBuilder) DryRun() *StealthTransferBuilder {
	b.dryRun = true
	return b
}

// Intent validates the revealed-balance bucket and assembles the StealthTransferIntent.
//
// It enforces two input-validation guards before the core call (it computes no proof and no
// confidential balance — that stays in the core):
//   - the sum of every output's RevealedAmount must equal the declared revealed-output total
//     (ToRevealedOutput); a mismatch is a VALIDATION error naming both totals;
//   - a confidential-input spend with no revealed input must set PayFeeFromRevealed, or the
//     account never signs the fee — a missing flag is an actionable VALIDATION error.
func (b *StealthTransferBuilder) Intent(fee uint64) (StealthTransferIntent, error) {
	for idx, inRes := range b.inputResources {
		if inRes != "" && inRes != b.resource {
			return StealthTransferIntent{}, &Error{
				Code:    "VALIDATION",
				Message: fmt.Sprintf("stealth input %d has resource %q, which does not match transfer resource %q", idx, inRes, b.resource),
			}
		}
	}
	var perOutputRevealed U128
	overflow := b.revealedOverflow
	for idx, o := range b.outputs {
		if o.ResourceAddress != "" && o.ResourceAddress != b.resource {
			return StealthTransferIntent{}, &Error{
				Code:    "VALIDATION",
				Message: fmt.Sprintf("stealth output %d has resource %q, which does not match transfer resource %q", idx, o.ResourceAddress, b.resource),
			}
		}
		var of bool
		perOutputRevealed, of = perOutputRevealed.add(o.RevealedAmount)
		overflow = overflow || of
	}
	if overflow {
		return StealthTransferIntent{}, &Error{Code: "VALIDATION", Message: "revealed amounts overflow 128 bits"}
	}
	if perOutputRevealed != b.revealedOutput {
		return StealthTransferIntent{}, &Error{
			Code: "VALIDATION",
			Message: fmt.Sprintf(
				"revealed-output mismatch: per-output revealed amounts sum to %s but the declared revealed-output total is %s",
				perOutputRevealed, b.revealedOutput,
			),
		}
	}
	if len(b.inputs) > 0 && b.revealedInput.IsZero() && !b.payFeeFromRevealed {
		return StealthTransferIntent{}, &Error{
			Code:    "VALIDATION",
			Message: "confidential-input spend with no revealed input must set PayFeeFromRevealed so the account key signs the fee",
		}
	}

	return StealthTransferIntent{
		FromAccount:          b.from,
		ResourceAddress:      b.resource,
		Fee:                  fee,
		Inputs:               b.inputs,
		Outputs:              b.outputs,
		RevealedInputAmount:  b.revealedInput,
		RevealedOutputAmount: b.revealedOutput,
		MinEpoch:             b.minEpoch,
		MaxEpoch:             b.maxEpoch,
		DryRun:               b.dryRun,
		PayFeeFromRevealed:   b.payFeeFromRevealed,
	}, nil
}
