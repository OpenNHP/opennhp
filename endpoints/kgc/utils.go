package kgc

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
)

func GenerateRandomNumber(N *big.Int) (*big.Int, error) {
	r, err := rand.Int(rand.Reader, N)
	if err != nil {
		return nil, err
	}

	if r.Cmp(big.NewInt(0)) == 0 {
		return nil, fmt.Errorf("random number is zero")
	}

	return r, nil
}

// EncodePair encodes a point (X, Y) or a signature (r, s) as two fixed-width
// big-endian halves, the layout the decoders split. big.Int.Bytes drops leading
// zeros, so joining the raw bytes would shift the split for 1 value in 128.
// n is the modulus; a and b must be reduced by it, or FillBytes panics.
func EncodePair(a, b, n *big.Int) []byte {
	size := (n.BitLen() + 7) / 8
	out := make([]byte, 2*size)
	a.FillBytes(out[:size])
	b.FillBytes(out[size:])
	return out
}

func GetExeDirPath() (string, error) {
	exeFilePath, err := os.Executable()
	if err != nil {
		return "", err
	}

	return filepath.Dir(exeFilePath), nil
}
