//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"crypto/mlkem"
	"crypto/sha512"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	issuerRole = "issuer"
	acRole     = "ac"
	agentRole  = "agent"
	serverRole = "server"
)

// Keygen creates a new lab directory. Never replace a key or reset a journal.
func Keygen(role, dir string) error {
	if role != agentRole && role != serverRole && role != issuerRole && role != acRole {
		return errors.New("expected agent, server, issuer or ac")
	}
	var pair mikePair
	defer clear(pair.private[:])
	if !pair.generate() {
		return errors.New("MIKE key generation failed")
	}
	pub := pair.public[:]
	priv := append(pair.public[:], pair.private[:]...)
	defer clear(priv)
	if role == serverRole || role == acRole {
		kem, err := mlkem.GenerateKey768()
		if err != nil {
			return err
		}
		seed := kem.Bytes()
		defer clear(seed)
		priv = append(priv, seed...)
		defer clear(priv)
		pub = append(pub, kem.EncapsulationKey().Bytes()...)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	complete := false
	defer func() {
		if !complete {
			// Remove only files created in our fresh directory. Never recurse.
			for _, name := range []string{"private", "public", "journal"} {
				_ = root.Remove(name)
			}
			_ = os.Remove(dir)
		}
	}()
	if role == serverRole || role == acRole {
		if err = root.WriteFile("journal", journalHeader(pair.public), 0600); err != nil {
			return err
		}
	}
	if err = saveKey(root, role, "private", priv); err != nil {
		return err
	}
	if err = saveKey(root, role, "public", pub); err != nil {
		return err
	}
	complete = true
	return nil
}

// The checksum detects accidental damage and role mistakes. Authenticate
// the public file through the provisioning channel before use.
func saveKey(root *os.Root, role, name string, raw []byte) error {
	data := append(raw, digest([]byte(suite+role+"/"+name), raw)...)
	defer clear(data)
	return root.WriteFile(name, data, 0600)
}

func readKey(path, role, name string, size int) ([]byte, error) {
	f, err := os.OpenFile(filepath.Clean(path), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || (name == "private" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("expected regular key file with owner-only private access")
	}
	buf, err := io.ReadAll(io.LimitReader(f, int64(size+sha512.Size384+1)))
	if err != nil || len(buf) != size+sha512.Size384 || !bytes.Equal(buf[size:], digest([]byte(suite+role+"/"+name), buf[:size])) {
		clear(buf)
		return nil, errors.New("wrong or damaged lab key")
	}
	return buf[:size], nil
}

func localKey(dir, role string) (*mikePair, *mlkem.DecapsulationKey768, error) {
	p := new(mikePair)
	size := len(p.public) + len(p.private)
	if role == serverRole || role == acRole {
		size += mlkem.SeedSize
	}
	raw, err := readKey(filepath.Join(dir, "private"), role, "private", size)
	if err != nil {
		return nil, nil, err
	}
	defer clear(raw)
	var kem *mlkem.DecapsulationKey768
	if role == serverRole || role == acRole {
		kem, err = mlkem.NewDecapsulationKey768(raw[size-mlkem.SeedSize:])
		if err != nil {
			return nil, nil, err
		}
	}
	copy(p.public[:], raw)
	copy(p.private[:], raw[len(p.public):])
	return p, kem, nil
}
