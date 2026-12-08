# Configure nhp-db storage uploads

Set `StorageUploadScheme = "https"` in `nhp-db`'s `config.toml` to send storage uploads directly over HTTPS with certificate verification. This mode does not probe over HTTP. HTTP responses, forged or otherwise, cannot switch an explicitly configured HTTPS upload to plaintext; TLS verification errors stop the upload.

Before upgrading, check the server address in `nhp-db`'s `server.toml`. Its host and port must serve HTTPS, and the certificate must cover that host. If the certificate is issued by a private CA, add `StorageTLSCAFile = "etc/storage-ca.pem"` to `nhp-db`'s `config.toml`; the file must contain PEM certificates. The system trust store remains available. Restart `nhp-db` after changing either setting.

For an intentionally plaintext storage endpoint, set `StorageUploadScheme = "http"` in `config.toml` and restart. Upload contents and signatures then travel over plaintext. Explicit `https` and `http` modes do not follow redirects.

Existing configurations without `StorageUploadScheme` retain the old automatic selection: `nhp-db` probes over HTTP, treats a 400 response as HTTPS, and otherwise uploads over HTTP. This is kept to avoid breaking existing HTTP-only deployments. The probe is unauthenticated, so an on-path attacker can influence the choice. `nhp-db` logs a warning at startup for this legacy mode. Operators requiring protection against downgrade must set `StorageUploadScheme = "https"`. The legacy default should only be removed in a separately announced breaking release.

This setting affects the storage upload HTTP connection only. It does not change the NHP UDP handshake or other HTTP clients.
