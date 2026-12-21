package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OpenNHP/opennhp/endpoints/kgc"
	"github.com/OpenNHP/opennhp/endpoints/kgc/user"
)

// writeEmptyConfig puts the shipped config where setup looks for it: in etc/
// next to the executable, which is this package's test binary. It only uses a
// directory it created: a debugger or `go test -c` puts the binary in the
// package directory, where etc/ is the tracked config.
func writeEmptyConfig(t *testing.T) {
	t.Helper()
	exeDir, err := kgc.GetExeDirPath()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join("etc", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(exeDir, "etc")
	if err := os.Mkdir(dir, 0o700); os.IsExist(err) {
		t.Skipf("%s already exists and is not this test's to overwrite", dir)
	} else if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// setup, then load the config it wrote, then keygen, sign and verify.
//
// One coordinate in 256 starts with a zero byte, so each part repeats often
// enough to meet some: a key or signature encoded without its leading zeros is
// split in the wrong place when it is read back.
func TestSetupKeygenSignVerify(t *testing.T) {
	writeEmptyConfig(t)

	const userId = "alice@example.com"
	const message = "hello"

	rounds := 1000
	if testing.Short() {
		rounds = 50
	}
	for i := 0; i < rounds; i++ {
		if err := setUp(); err != nil {
			t.Fatalf("setup %d: %v", i, err)
		}
		k, err := kgc.NewKGCImplFromConfig()
		if err != nil {
			t.Fatalf("load config %d: %v", i, err)
		}
		master := k.GetMasterKey()
		x, y := k.ScalarBaseMult(master.Ms.Bytes())
		if master.PpubX.Cmp(x) != 0 || master.PpubY.Cmp(y) != 0 {
			t.Fatalf("setup %d: the public key read back does not belong to the private key", i)
		}

		u := user.NewUser(k.Curve, k.GetHash(), master)
		partial, err := u.GenerateUserPartialKey()
		if err != nil {
			t.Fatal(err)
		}
		kgcPartial, err := k.GenerateKGCUserPartialKey(userId, partial.PubX, partial.PubY)
		if err != nil {
			t.Fatal(err)
		}
		full, err := u.GenerateUserFullKey(kgcPartial, partial)
		if err != nil {
			t.Fatal(err)
		}
		if verifyErr := u.VerifyFullKey(full, userId); verifyErr != nil {
			t.Fatalf("keygen %d: %v", i, verifyErr)
		}

		r, s, err := u.Sign(base64.StdEncoding.EncodeToString(full.PrivateKey.Bytes()), message)
		if err != nil {
			t.Fatal(err)
		}
		declared := base64.StdEncoding.EncodeToString(kgc.EncodePair(full.PubX, full.PubY, k.Params().P))
		signature := base64.StdEncoding.EncodeToString(kgc.EncodePair(r, s, k.Params().N))
		if !u.Verify(declared, userId, message, signature) {
			t.Fatalf("round %d: a valid signature was rejected", i)
		}
		if u.Verify(declared, userId, "another message", signature) {
			t.Fatalf("round %d: a signature was accepted for another message", i)
		}
	}
}

// Malformed keys and signatures are refused, not split in the wrong place or
// read past their end.
func TestMalformedInputIsRejected(t *testing.T) {
	writeEmptyConfig(t)
	if err := setUp(); err != nil {
		t.Fatal(err)
	}
	k, err := kgc.NewKGCImplFromConfig()
	if err != nil {
		t.Fatal(err)
	}

	const userId, message = "alice@example.com", "hello"
	u := user.NewUser(k.Curve, k.GetHash(), k.GetMasterKey())
	partial, err := u.GenerateUserPartialKey()
	if err != nil {
		t.Fatal(err)
	}
	kgcPartial, err := k.GenerateKGCUserPartialKey(userId, partial.PubX, partial.PubY)
	if err != nil {
		t.Fatal(err)
	}
	full, err := u.GenerateUserFullKey(kgcPartial, partial)
	if err != nil {
		t.Fatal(err)
	}
	r, s, err := u.Sign(base64.StdEncoding.EncodeToString(full.PrivateKey.Bytes()), message)
	if err != nil {
		t.Fatal(err)
	}
	key := kgc.EncodePair(full.PubX, full.PubY, k.Params().P)
	signature := kgc.EncodePair(r, s, k.Params().N)
	verify := func(key, signature []byte) bool {
		return u.Verify(base64.StdEncoding.EncodeToString(key), userId, message, base64.StdEncoding.EncodeToString(signature))
	}
	if !verify(key, signature) {
		t.Fatal("a valid signature was rejected")
	}

	offCurve := bytes.Clone(key)
	offCurve[len(offCurve)-1] ^= 1
	malformed := map[string]func(valid []byte) []byte{
		"empty":     func([]byte) []byte { return nil },
		"short":     func(v []byte) []byte { return v[:10] },
		"odd":       func(v []byte) []byte { return v[:len(v)-1] },
		"long":      func(v []byte) []byte { return append(bytes.Clone(v), 0) },
		"too large": func(v []byte) []byte { return bytes.Repeat([]byte{0xff}, len(v)) },
		"zero":      func(v []byte) []byte { return make([]byte, len(v)) },
	}
	for name, change := range malformed {
		if verify(change(key), signature) {
			t.Errorf("%s public key was accepted", name)
		}
		if verify(key, change(signature)) {
			t.Errorf("%s signature was accepted", name)
		}
	}
	if _, _, offErr := u.CalculateFullPublicKey(base64.StdEncoding.EncodeToString(offCurve), userId); offErr == nil {
		t.Error("a public key that is not on the curve was accepted")
	}

	exeDir, err := kgc.GetExeDirPath()
	if err != nil {
		t.Fatal(err)
	}
	masterPriv := k.GetMasterKey().Ms.Bytes()
	masterPub := kgc.EncodePair(k.GetMasterKey().PpubX, k.GetMasterKey().PpubY, k.Params().P)
	for _, tt := range []struct {
		name      string
		priv, pub []byte
		wantErr   string
	}{
		{"valid", masterPriv, masterPub, ""},
		{"short public key", masterPriv, masterPub[:10], "invalid MasterPublicKeyBase64"},
		{"off-curve public key", masterPriv, offCurve, "not a point on the curve"},
		{"zero private key", []byte{0}, masterPub, "invalid MasterPrivateKeyBase64"},
		{"too large private key", k.Params().N.Bytes(), masterPub, "invalid MasterPrivateKeyBase64"},
		{"public key of another pair", masterPriv, key, "does not belong"},
	} {
		config := fmt.Sprintf("MasterPrivateKeyBase64 = %q\nMasterPublicKeyBase64 = %q\n",
			base64.StdEncoding.EncodeToString(tt.priv), base64.StdEncoding.EncodeToString(tt.pub))
		if err := os.WriteFile(filepath.Join(exeDir, "etc", "config.toml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		_, loadErr := kgc.NewKGCImplFromConfig()
		if tt.wantErr == "" {
			if loadErr != nil {
				t.Errorf("%s: %v", tt.name, loadErr)
			}
		} else if loadErr == nil || !strings.Contains(loadErr.Error(), tt.wantErr) {
			t.Errorf("%s: got error %v, want one containing %q", tt.name, loadErr, tt.wantErr)
		}
	}
}
