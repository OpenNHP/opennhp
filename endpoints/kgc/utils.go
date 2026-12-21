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
// big-endian halves, the layout DecodePair splits. big.Int.Bytes drops leading
// zeros, so joining the raw bytes would shift the split for 1 value in 128.
// n is the modulus; a and b must be reduced by it, or FillBytes panics.
func EncodePair(a, b, n *big.Int) []byte {
	size := (n.BitLen() + 7) / 8
	out := make([]byte, 2*size)
	a.FillBytes(out[:size])
	b.FillBytes(out[size:])
	return out
}

// DecodePair splits what EncodePair wrote for the same modulus n. It rejects
// any other length and values that are not reduced by n.
func DecodePair(data []byte, n *big.Int) (a, b *big.Int, err error) {
	size := (n.BitLen() + 7) / 8
	if len(data) != 2*size {
		return nil, nil, fmt.Errorf("expected %d bytes, got %d", 2*size, len(data))
	}
	a = new(big.Int).SetBytes(data[:size])
	b = new(big.Int).SetBytes(data[size:])
	if a.Cmp(n) >= 0 || b.Cmp(n) >= 0 {
		return nil, nil, fmt.Errorf("value out of range")
	}
	return a, b, nil
}

func GetExeDirPath() (string, error) {
	exeFilePath, err := os.Executable()
	if err != nil {
		return "", err
	}

	return filepath.Dir(exeFilePath), nil
}
