package ootle

import "fmt"

// Account is a complete account identity: an account keypair, its view keypair, and the
// derived account component address. It bundles everything the Send* and scan paths need so
// callers never hand-roll the hex-decode/derive dance or thread two keypairs by hand.
type Account struct {
	Keys    AccountKeyPair
	View    ViewKeyPair
	Address string
}

// NewAccount mints a fresh production identity: a random account keypair, a random view keypair,
// and the account component address derived from the account public key.
func NewAccount() (Account, error) {
	keys, err := GenerateAccountKey()
	if err != nil {
		return Account{}, err
	}
	view, err := GenerateViewKey()
	if err != nil {
		return Account{}, err
	}
	addr, err := keys.DeriveAddress()
	if err != nil {
		return Account{}, err
	}
	return Account{Keys: keys, View: view, Address: addr}, nil
}

// AccountFromSeed deterministically derives a complete identity from a single 32-byte seed. The
// account and view keypairs use distinct KDF branches, so one seed yields both; the same seed
// reproduces the same Account.
func AccountFromSeed(seed [32]byte) (Account, error) {
	keys, err := DeriveAccountKeyFromSeed(seed)
	if err != nil {
		return Account{}, err
	}
	view, err := DeriveViewKeyFromSeed(seed)
	if err != nil {
		return Account{}, err
	}
	addr, err := keys.DeriveAddress()
	if err != nil {
		return Account{}, err
	}
	return Account{Keys: keys, View: view, Address: addr}, nil
}

// TransferKeys returns the production key bundle for a public transfer.
func (a Account) TransferKeys() PublicTransferKeys {
	return a.Keys.TransferKeys()
}

// StealthKeys returns the production key bundle for a stealth send: the account and view secrets
// (the production path draws a fresh random build seed internally).
func (a Account) StealthKeys() StealthProductionKeys {
	return StealthProductionKeys{AccountSecret: a.Keys.AccountSecret, ViewSecret: a.View.ViewSecret}
}

// ScanKeys returns the scan bundle for receiving stealth outputs addressed to this account: the
// view secret and the account public key, which together confirm ownership (spend key + UTXO tag).
// It holds no account secret, so a view-only wallet builds the same bundle.
func (a Account) ScanKeys() StealthScanKeys {
	return StealthScanKeys{ViewSecret: a.View.ViewSecret, AccountPublicKey: a.Keys.AccountPublicKey}
}

// String formats the public identity fields while redacting AccountSecret and ViewSecret
// so accidental logging (%s, %v, %+v) never leaks raw private key hex.
func (a Account) String() string {
	return fmt.Sprintf(
		"Account{Address:%s AccountPublicKey:%s ViewPublicKey:%s AccountSecret:[REDACTED] ViewSecret:[REDACTED]}",
		a.Address, a.Keys.AccountPublicKey, a.View.ViewPublicKey,
	)
}

// GoString redacts AccountSecret and ViewSecret when formatting with %#v.
func (a Account) GoString() string {
	return fmt.Sprintf(
		"ootle.Account{Keys:ootle.AccountKeyPair{AccountSecret:\"[REDACTED]\", AccountPublicKey:%q}, View:ootle.ViewKeyPair{ViewSecret:\"[REDACTED]\", ViewPublicKey:%q}, Address:%q}",
		a.Keys.AccountPublicKey, a.View.ViewPublicKey, a.Address,
	)
}
