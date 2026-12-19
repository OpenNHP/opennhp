package db

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/common/storageauth"
	"github.com/OpenNHP/opennhp/nhp/core"
	ztdolib "github.com/OpenNHP/opennhp/nhp/core/ztdo"
	"github.com/OpenNHP/opennhp/nhp/log"
	"github.com/OpenNHP/opennhp/nhp/utils"
)

type DataPrivateKeyStore struct {
	DataPrivateKeyBase64    string `json:"dataPrivateKeyBase64"`
	ProviderPublicKeyBase64 string `json:"providerPublicKeyBase64"`
}

// NewDataPrivateKeyStore create a new DataPrivateKeyStore
func NewDataPrivateKeyStore(providerPublicKeyBase64 string) *DataPrivateKeyStore {
	return &DataPrivateKeyStore{
		ProviderPublicKeyBase64: providerPublicKeyBase64,
	}
}

// NewDataPrivateKeyStoreWith create a new DataPrivateKeyStore with doId
func NewDataPrivateKeyStoreWith(doId string) (*DataPrivateKeyStore, error) {
	if err := common.ValidateDoID(doId); err != nil {
		log.Warning("db[NewDataPrivateKeyStoreWith] rejected DoId=%q: %v", common.TruncateDoIDForLog(doId), err)
		return nil, err
	}

	etcDir := filepath.Join(common.ExeDirPath, "etc", "ztdo")
	fileName := "data-key-" + doId + ".json"
	fullPath := filepath.Join(etcDir, fileName)

	// open and read all the content in file
	file, err := os.Open(fullPath)
	if err != nil {
		log.Error("db[NewDataPrivateKeyStoreWith] DoId=%q open: %v", common.TruncateDoIDForLog(doId), err)
		return nil, common.ErrDataPrivateKeyStore
	}
	defer func() { _ = file.Close() }()

	fileContentByte, err := io.ReadAll(file)
	if err != nil {
		log.Error("db[NewDataPrivateKeyStoreWith] DoId=%q read: %v", common.TruncateDoIDForLog(doId), err)
		return nil, common.ErrDataPrivateKeyStore
	}

	d := &DataPrivateKeyStore{}
	if err := d.fromJson(fileContentByte); err != nil {
		log.Error("db[NewDataPrivateKeyStoreWith] DoId=%q unmarshal: %v", common.TruncateDoIDForLog(doId), err)
		return nil, common.ErrDataPrivateKeyStore
	}

	return d, nil
}

func (d *DataPrivateKeyStore) Generate(mode ztdolib.DataKeyPairECCMode) (privateKey []byte) {
	ecdh := core.NewECDH(mode.ToEccType())
	d.DataPrivateKeyBase64 = ecdh.PrivateKeyBase64()
	return ecdh.PrivateKey()
}

// Save saves the dataPrivateKeyBase64 to a file, the format of file name is data-<doId>.json
// Notes: this default way to store data private key is not safe. In the wild environment, need to use a secure way to store data private key.
func (d *DataPrivateKeyStore) Save(doId string) error {
	if err := common.ValidateDoID(doId); err != nil {
		log.Warning("db[DataPrivateKeyStore.Save] rejected DoId=%q: %v", common.TruncateDoIDForLog(doId), err)
		return err
	}

	// Make sure the etc directory exists
	etcDir := filepath.Join(common.ExeDirPath, "etc", "ztdo")
	if err := os.MkdirAll(etcDir, 0700); err != nil {
		log.Error("db[DataPrivateKeyStore.Save] DoId=%q mkdir: %v", common.TruncateDoIDForLog(doId), err)
		return common.ErrDataPrivateKeyStore
	}

	fileName := "data-key-" + doId + ".json"
	fullPath := filepath.Join(etcDir, fileName)
	file, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		log.Error("db[DataPrivateKeyStore.Save] DoId=%q create: %v", common.TruncateDoIDForLog(doId), err)
		return common.ErrDataPrivateKeyStore
	}
	saved := false
	defer func() {
		_ = file.Close()
		if !saved {
			_ = os.Remove(fullPath)
		}
	}()

	if _, err := file.Write(d.toJson()); err != nil {
		log.Error("db[DataPrivateKeyStore.Save] DoId=%q write: %v", common.TruncateDoIDForLog(doId), err)
		return common.ErrDataPrivateKeyStore
	}
	if err := file.Close(); err != nil {
		log.Error("db[DataPrivateKeyStore.Save] DoId=%q close: %v", common.TruncateDoIDForLog(doId), err)
		return common.ErrDataPrivateKeyStore
	}
	saved = true

	return nil
}

func (d *DataPrivateKeyStore) Delete(doId string) error {
	if err := common.ValidateDoID(doId); err != nil {
		log.Warning("db[DataPrivateKeyStore.Delete] rejected DoId=%q: %v", common.TruncateDoIDForLog(doId), err)
		return err
	}

	etcDir := filepath.Join(common.ExeDirPath, "etc", "ztdo")
	fileName := "data-key-" + doId + ".json"
	fullPath := filepath.Join(etcDir, fileName)

	// delete the file
	if err := os.Remove(fullPath); err != nil {
		log.Error("db[DataPrivateKeyStore.Delete] DoId=%q remove: %v", common.TruncateDoIDForLog(doId), err)
		return common.ErrDataPrivateKeyStore
	}
	return nil
}

func (d *DataPrivateKeyStore) toJson() []byte {
	dataPrkStoreJson, err := json.Marshal(d)
	if err != nil {
		return []byte("{}")
	} else {
		return dataPrkStoreJson
	}
}

func (d *DataPrivateKeyStore) fromJson(jsonData []byte) error {
	err := json.Unmarshal(jsonData, d)
	if err != nil {
		return fmt.Errorf("json parsing error: %s", err)
	}
	return nil
}

type AppParams struct {
	Mode                    string // the mode of operation: none, encrypt and decrypt
	Source                  string // the path of plaintext data
	DsType                  string // the type of data source: stream, online and offline
	Output                  string // path of output file
	SmartPolicy             string // path of smart policy
	Metadata                string // path of metadata
	ZtdoFilePath            string // path of ztdo file when mode is decrypt
	ZtdoId                  string // identifier of ztdo file
	DataPrivateKeyBase64    string
	AccessUrl               string // path of access url of ztdo
	ProviderPublicKeyBase64 string
}

func (a *AppParams) NewSmartPolicy() (common.SmartPolicy, error) {
	file, err := os.Open(a.SmartPolicy)
	if err != nil {
		return common.SmartPolicy{}, fmt.Errorf("could not open file: %v", err)
	}
	defer file.Close()

	fileContentByte, err := io.ReadAll(file)
	if err != nil {
		return common.SmartPolicy{}, fmt.Errorf("error reading file: %v", err)
	}

	var config common.SmartPolicy

	err = json.Unmarshal(fileContentByte, &config)
	if err != nil {
		return common.SmartPolicy{}, fmt.Errorf("json parsing error: %s", err)
	}

	spoId, err := utils.GenerateUUIDv4()
	if err != nil {
		return common.SmartPolicy{}, fmt.Errorf("error generating spoId: %v", err)
	}

	config.PolicyId = spoId

	return config, nil
}

func (a *AppParams) GetMetadata() (string, error) {
	if a.Metadata == "" {
		return "", nil
	}

	content, err := os.ReadFile(a.Metadata)
	if err != nil {
		return "", err
	}

	return string(content), nil
}

func (a *AppParams) LoadMetadataAsStruct() (map[string]any, error) {
	var metadata map[string]any

	if a.Metadata == "" {
		return metadata, nil
	}

	content, err := os.ReadFile(a.Metadata)
	if err != nil {
		return metadata, nil
	}

	err = json.Unmarshal(content, &metadata)
	if err != nil {
		return nil, err
	}

	return metadata, nil
}

func (a *UdpDevice) UploadFileToNHPServer(filePath string) (string, error) {
	// Pick the nhp-server once: GetServerPeer ranges over a map, so with
	// several servers in server.toml separate calls can return different
	// ones, and the upload must be signed for the server it is sent to.
	serverPeer := a.GetServerPeer()
	if serverPeer == nil {
		return "", fmt.Errorf("no nhp-server configured")
	}
	scheme := ""
	caFile := ""
	if a.config != nil {
		if a.config.StorageUploadScheme != "" {
			scheme = a.config.StorageUploadScheme
		}
		caFile = a.config.StorageTLSCAFile
	}
	if scheme != "" && scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("invalid storage upload scheme %q: use https or http", scheme)
	}
	if scheme != "https" && caFile != "" {
		return "", fmt.Errorf("StorageTLSCAFile requires HTTPS storage uploads")
	}
	// An absent setting retains the old probe-based selection so existing
	// deployments continue to work. Only explicit HTTPS is downgrade-safe.
	if scheme == "" {
		probeURL := fmt.Sprintf("http://%s/", serverPeer.Host())
		probeResponse, err := http.Get(probeURL) //nolint:gosec // G107: configured server peer
		if err != nil {
			return "", err
		}
		_ = probeResponse.Body.Close()
		scheme = "http"
		if probeResponse.StatusCode == http.StatusBadRequest {
			scheme = "https"
		}
	}
	httpHost := fmt.Sprintf("%s://%s/", scheme, serverPeer.Host())
	client := &http.Client{
		Timeout: 120 * time.Minute,
	}
	if a.config != nil && a.config.StorageUploadScheme != "" {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	if caFile != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			return "", fmt.Errorf("load system CAs for storage upload: %w", err)
		}
		pem, err := os.ReadFile(filepath.Join(ExeDirPath, caFile))
		if err != nil {
			return "", fmt.Errorf("load storage TLS CA file: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return "", fmt.Errorf("storage TLS CA file contains no certificates")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
		client.Transport = transport
		defer transport.CloseIdleConnections()
	}

	file, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("could not open file: %v", err)
	}
	defer file.Close()

	fileInfo, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("could not get file info: %v", err)
	}

	// create upload progress
	progress := &UploadProgress{
		TotalSize: fileInfo.Size(),
	}

	startTime := time.Now()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return "", fmt.Errorf("could not create form file: %v", err)
	}

	progressReader := &ProgressReader{
		Reader:   file,
		Progress: progress,
	}

	_, err = io.Copy(part, progressReader)
	if err != nil {
		return "", fmt.Errorf("could not copy file to server: %v", err)
	}

	err = writer.Close()
	if err != nil {
		return "", fmt.Errorf("could not close writer: %v", err)
	}

	uploadUrl := httpHost + "storage/upload"

	req, err := http.NewRequest("POST", uploadUrl, body)
	if err != nil {
		return "", fmt.Errorf("could not create request: %v", err)
	}

	req.Header.Set("Content-Type", writer.FormDataContentType())
	signedAs, signErr := a.signStorageRequest(req, body.Bytes(), serverPeer)
	if signErr != nil {
		return "", fmt.Errorf("could not sign upload request: %v", signErr)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not send storage upload request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusServiceUnavailable {
		return "", fmt.Errorf("nhp-server is temporarily refusing signed storage requests (503); retry later")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return "", fmt.Errorf("nhp-server refused the upload signature (401): its db.toml must list this nhp-db's public key %s, "+
			"of the same scheme (curve25519 or SM2) as the nhp-server key in this nhp-db's server.toml, and the clocks must agree within %s",
			signedAs, storageauth.MaxClockSkew)
	}
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)

		return "", fmt.Errorf("unexpected status code: %d, content: %s", resp.StatusCode, string(bodyBytes))
	}

	// read response body
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("could not read response body: %v", err)
	}

	// parse response body
	var respBody ServerResponse

	err = json.Unmarshal(bodyBytes, &respBody)
	if err != nil {
		return "", fmt.Errorf("could not parse response body: %v", err)
	}

	duration := time.Since(startTime)
	speed := float64(progress.TotalSize) / duration.Seconds() / (1024 * 1024)

	// change the chinese to english
	fmt.Printf("\nUpload %s to %s success! (time: %.2fs, speed: %.2fMB/s)\n",
		filePath, httpHost+respBody.FileURI, duration.Seconds(), speed)

	return httpHost + respBody.FileURI, nil
}

type UploadProgress struct {
	TotalSize   int64
	BytesRead   int64
	UploadID    string
	LastPercent int
}

type ServerResponse struct {
	Message string `json:"message"`
	FileURI string `json:"file_uri"`
	UUID    string `json:"uuid"`
	MD5     string `json:"md5"`
}

type ProgressReader struct {
	Reader   io.Reader
	Progress *UploadProgress
}

func (pr *ProgressReader) Read(p []byte) (n int, err error) {
	n, err = pr.Reader.Read(p)
	if err == nil {
		pr.Progress.BytesRead += int64(n)

		// calculate percent of upload progress
		percent := int(float64(pr.Progress.BytesRead) / float64(pr.Progress.TotalSize) * 100)
		if percent > pr.Progress.LastPercent && percent%5 == 0 {
			pr.Progress.LastPercent = percent
			pr.displayProgress(percent)
		}
	}
	return
}

// displayProgress
func (pr *ProgressReader) displayProgress(percent int) {
	// barLength is the length of progress bar
	const barLength = 50
	completed := int(float64(barLength) * float64(percent) / 100)

	// create progress bar string
	bar := make([]byte, barLength)
	for i := 0; i < barLength; i++ {
		if i < completed {
			bar[i] = '='
		} else if i == completed {
			bar[i] = '>'
		} else {
			bar[i] = ' '
		}
	}

	// calculate uploaded MB and total MB
	uploadedMB := float64(pr.Progress.BytesRead) / (1024 * 1024)
	totalMB := float64(pr.Progress.TotalSize) / (1024 * 1024)

	fmt.Printf("\r[%s] %3d%%  %.2f/%.2f MB",
		string(bar), percent, uploadedMB, totalMB)
}

// signStorageRequest authenticates a request to the nhp-server /storage
// API with this nhp-db's NHP key (see package storageauth), covering body,
// which must be the request's whole body. serverPeer must be the server the
// request is sent to: the signature is bound to its key. The scheme follows
// that key: a 32-byte key means curve25519, a 64-byte key SM2; the server
// must list this nhp-db's key of the same scheme in its db.toml. It returns
// the public key it signed as.
func (a *UdpDevice) signStorageRequest(req *http.Request, body []byte, serverPeer *core.UdpPeer) (string, error) {
	if serverPeer == nil {
		return "", fmt.Errorf("no nhp-server configured")
	}
	serverPub := serverPeer.PublicKey()

	var scheme int
	var selfPub string
	switch len(serverPub) {
	case core.PublicKeySize:
		scheme, selfPub = common.CIPHER_SCHEME_CURVE, a.device.PublicKeyBase64()
	case core.PublicKeySizeEx:
		scheme, selfPub = common.CIPHER_SCHEME_GMSM, a.device.PublicKeyExBase64()
	default:
		return "", fmt.Errorf("unexpected nhp-server public key size %d", len(serverPub))
	}
	ecdh := a.device.GetEcdhByCipherScheme(scheme)
	if ecdh == nil {
		return "", fmt.Errorf("no local key for the server's scheme")
	}
	secret := ecdh.SharedSecret(serverPub)
	if secret == nil {
		return "", fmt.Errorf("ECDH with the nhp-server key failed")
	}

	// Sign the server key in its canonical encoding (the server encodes its
	// own key the same way), not as written in server.toml.
	sr, err := storageauth.NewRequest(req.Method, req.URL.Path, body, selfPub, base64.StdEncoding.EncodeToString(serverPub))
	if err != nil {
		return "", err
	}
	sr.SetHeaders(req.Header, storageauth.Sign(secret, sr))
	return selfPub, nil
}
