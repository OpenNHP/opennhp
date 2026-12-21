package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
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
