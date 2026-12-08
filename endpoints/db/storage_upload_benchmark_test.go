package db

import (
	"testing"

	"github.com/OpenNHP/opennhp/nhp/common"
)

// BenchmarkStorageUploadHTTP measures the complete broker upload, including
// request signing, against a loopback HTTP server. The baseline performs a
// plaintext probe before every upload; the explicit-scheme version does not.
func BenchmarkStorageUploadHTTP(b *testing.B) {
	a, _ := newUploadDevice(b, common.CIPHER_SCHEME_CURVE, &fakeStorageServer{})
	file := writeUploadFile(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := a.UploadFileToNHPServer(file); err != nil {
			b.Fatal(err)
		}
	}
}
