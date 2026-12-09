package db

import (
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/OpenNHP/opennhp/nhp/common"
)

func useUploadServer(t *testing.T, a *UdpDevice, serverURL string) {
	t.Helper()
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(serverURL, "https://"), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	peer := a.GetServerPeer()
	peer.Ip, peer.Port = host, port
}

func TestStorageUploadForgedHTTPProbeCannotChoosePlaintext(t *testing.T) {
	handler := &fakeStorageServer{}
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
	a.config.StorageUploadScheme = "https"
	_, err := a.UploadFileToNHPServer(writeUploadFile(t))
	if err == nil || handler.probes != 0 || handler.checked {
		t.Fatalf("HTTPS to an HTTP-only endpoint: err=%v, probes=%d, uploaded=%t", err, handler.probes, handler.checked)
	}
}

func TestStorageUploadHTTPSVerificationFailureDoesNotFallback(t *testing.T) {
	handler := &fakeStorageServer{}
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
	tlsServer := httptest.NewTLSServer(handler)
	t.Cleanup(tlsServer.Close)
	useUploadServer(t, a, tlsServer.URL)
	a.config.StorageUploadScheme = "https"
	_, err := a.UploadFileToNHPServer(writeUploadFile(t))
	if err == nil || !strings.Contains(err.Error(), "certificate") || handler.checked || handler.probes != 0 {
		t.Fatalf("untrusted HTTPS: err=%v, probes=%d, uploaded=%t", err, handler.probes, handler.checked)
	}
}

func TestStorageUploadHTTPSWithConfiguredCA(t *testing.T) {
	handler := &fakeStorageServer{}
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
	tlsServer := httptest.NewTLSServer(handler)
	t.Cleanup(tlsServer.Close)
	useUploadServer(t, a, tlsServer.URL)
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsServer.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	a.config.StorageUploadScheme = "https"
	a.config.StorageTLSCAFile = caPath
	url, err := a.UploadFileToNHPServer(writeUploadFile(t))
	if err != nil || !handler.checked || !strings.HasPrefix(url, "https://") {
		t.Fatalf("verified HTTPS: url=%q, err=%v, uploaded=%t", url, err, handler.checked)
	}
}

func TestStorageUploadExplicitHTTPWithoutProbe(t *testing.T) {
	handler := &fakeStorageServer{}
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
	url, err := a.UploadFileToNHPServer(writeUploadFile(t))
	if err != nil || !handler.checked || handler.probes != 0 || !strings.HasPrefix(url, "http://") {
		t.Fatalf("explicit HTTP: url=%q, err=%v, probes=%d, uploaded=%t", url, err, handler.probes, handler.checked)
	}
}

func TestStorageUploadRejectsInvalidTransportConfigBeforeSending(t *testing.T) {
	tests := []struct {
		name   string
		scheme string
		caFile string
		want   string
	}{
		{name: "unknown scheme", scheme: "ftp", want: "invalid storage upload scheme"},
		{name: "HTTP with CA", scheme: "http", caFile: "ca.pem", want: "StorageTLSCAFile requires HTTPS"},
		{name: "legacy probe with CA", caFile: "ca.pem", want: "StorageTLSCAFile requires HTTPS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := &fakeStorageServer{}
			a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
			a.config.StorageUploadScheme = tt.scheme
			a.config.StorageTLSCAFile = tt.caFile
			_, err := a.UploadFileToNHPServer(writeUploadFile(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("unexpected transport configuration result: %v", err)
			}
			if handler.probes != 0 || handler.checked {
				t.Fatalf("invalid transport configuration contacted server: probes=%d, uploaded=%t", handler.probes, handler.checked)
			}
		})
	}
}

func TestStorageUploadHTTPSRejectsUnusableCAFileBeforeSending(t *testing.T) {
	for _, tt := range []struct {
		name string
		path func(*testing.T) string
		want string
	}{
		{
			name: "missing file",
			path: func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.pem") },
			want: "load storage TLS CA file",
		},
		{
			name: "invalid PEM",
			path: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "invalid.pem")
				if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
					t.Fatal(err)
				}
				return path
			},
			want: "contains no certificates",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			handler := &fakeStorageServer{}
			a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
			a.config.StorageUploadScheme = "https"
			a.config.StorageTLSCAFile = tt.path(t)
			_, err := a.UploadFileToNHPServer(writeUploadFile(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("unusable CA file result: %v", err)
			}
			if handler.probes != 0 || handler.checked {
				t.Fatalf("unusable CA file contacted server: probes=%d, uploaded=%t", handler.probes, handler.checked)
			}
		})
	}
}

func TestStorageUploadUnconfiguredHTTPKeepsLegacySelection(t *testing.T) {
	handler := &fakeStorageServer{}
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, handler)
	a.config.StorageUploadScheme = ""
	url, err := a.UploadFileToNHPServer(writeUploadFile(t))
	if err != nil || !handler.checked || handler.probes != 1 || !strings.HasPrefix(url, "http://") {
		t.Fatalf("legacy HTTP: url=%q, err=%v, probes=%d, uploaded=%t", url, err, handler.probes, handler.checked)
	}
}

func TestStorageUploadUnconfiguredBadRequestKeepsLegacyHTTPSSelection(t *testing.T) {
	probes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			probes++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		t.Error("unexpected plaintext upload")
	}))
	t.Cleanup(server.Close)
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, &fakeStorageServer{})
	useUploadServer(t, a, server.URL)
	a.config.StorageUploadScheme = ""
	if _, err := a.UploadFileToNHPServer(writeUploadFile(t)); err == nil || probes != 1 {
		t.Fatalf("legacy 400 response: err=%v, probes=%d", err, probes)
	}
}

func TestStorageUploadHTTPSDoesNotFollowRedirectToHTTP(t *testing.T) {
	a, _ := newUploadDevice(t, common.CIPHER_SCHEME_CURVE, &fakeStorageServer{})
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("followed redirect to HTTP")
	}))
	t.Cleanup(redirectTarget.Close)
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(tlsServer.Close)
	useUploadServer(t, a, tlsServer.URL)
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsServer.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	a.config.StorageUploadScheme = "https"
	a.config.StorageTLSCAFile = caPath
	if _, err := a.UploadFileToNHPServer(writeUploadFile(t)); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("redirect result: %v", err)
	}
}
