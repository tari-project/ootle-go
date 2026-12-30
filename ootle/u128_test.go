package ootle

import (
	"encoding/json"
	"math"
	"math/big"
	"testing"
)

func TestU128(t *testing.T) {
	v := U128{Hi: 1, Lo: 2}
	raw, err := json.Marshal(v)
	if err != nil || string(raw) != `{"hi":1,"lo":2}` {
		t.Fatalf("Marshal = %s, %v", raw, err)
	}
	var back U128
	if err := json.Unmarshal(raw, &back); err != nil || back != v {
		t.Fatalf("Unmarshal = %+v, %v", back, err)
	}
	if got, want := v.String(), "18446744073709551618"; got != want {
		t.Errorf("String = %s, want %s", got, want)
	}
	if got, ok := U128FromBig(v.Big()); !ok || got != v {
		t.Errorf("U128FromBig(Big) = %+v, %v", got, ok)
	}
	if _, ok := U128FromBig(new(big.Int).Lsh(big.NewInt(1), 128)); ok {
		t.Error("U128FromBig accepted 2^128")
	}
	if _, ok := U128FromBig(big.NewInt(-1)); ok {
		t.Error("U128FromBig accepted a negative value")
	}
	if n, ok := U128FromUint64(7).Uint64(); !ok || n != 7 {
		t.Errorf("Uint64 = %d, %v", n, ok)
	}
	if _, ok := v.Uint64(); ok {
		t.Error("Uint64 narrowed a value wider than a u64")
	}
}

func TestU128UnmarshalStrictAndOverwritesReceiver(t *testing.T) {
	reused := U128{Hi: 9, Lo: 42}
	if err := json.Unmarshal([]byte(`{"hi":0,"lo":7}`), &reused); err != nil {
		t.Fatalf("valid U128 unmarshal failed: %v", err)
	}
	if reused != (U128{Hi: 0, Lo: 7}) {
		t.Fatalf("reused U128 = %+v, want {Hi:0 Lo:7}", reused)
	}

	badInputs := []struct {
		name string
		raw  string
	}{
		{"null literal", `null`},
		{"empty object", `{}`},
		{"missing hi", `{"lo":5}`},
		{"missing lo", `{"hi":1}`},
		{"null hi", `{"hi":null,"lo":5}`},
		{"null lo", `{"hi":1,"lo":null}`},
		{"uppercase keys", `{"HI":1,"LO":2}`},
		{"extra field", `{"hi":1,"lo":2,"extra":3}`},
		{"negative word", `{"hi":0,"lo":-1}`},
		{"string word", `{"hi":0,"lo":"5"}`},
		{"bare number", `5`},
	}
	for _, tc := range badInputs {
		sentinel := U128{Hi: 3, Lo: 4}
		if err := json.Unmarshal([]byte(tc.raw), &sentinel); err == nil {
			t.Errorf("%s (%s): expected error, got %+v", tc.name, tc.raw, sentinel)
		}
		if sentinel != (U128{Hi: 3, Lo: 4}) {
			t.Errorf("%s (%s): mutated receiver on error to %+v", tc.name, tc.raw, sentinel)
		}
	}
}

// The builder sums revealed buckets at 128 bits: two max-u64 outputs reconcile with a matching
// total, which a u64 sum would have wrapped.
func TestStealthBuilder_RevealedSumIs128Bit(t *testing.T) {
	out := NewStealthOutput("aa", "bb", 1, TariResource).WithRevealed(math.MaxUint64)
	intent, err := NewStealthTransfer("component_x", TariResource).
		ToOutput(out).ToOutput(out).
		ToRevealedOutput(math.MaxUint64).ToRevealedOutput(math.MaxUint64).
		Intent(1)
	if err != nil {
		t.Fatalf("Intent: %v", err)
	}
	if want := (U128{Hi: 1, Lo: math.MaxUint64 - 1}); intent.RevealedOutputAmount != want {
		t.Fatalf("RevealedOutputAmount = %s, want %s", intent.RevealedOutputAmount, want)
	}
}
