# Configure nhp-db storage uploads

`nhp-db` now sends storage uploads directly over HTTPS by default and verifies the server certificate with the system trust store. It no longer probes the server over HTTP to choose a scheme. HTTP responses, forged or otherwise, cannot switch an HTTPS upload to plaintext; TLS verification errors stop the upload.

Before upgrading, check the server address in `nhp-db`'s `server.toml`. Its host and port must serve HTTPS, and the certificate must cover that host. If the certificate is issued by a private CA, add `StorageTLSCAFile = "etc/storage-ca.pem"` to `nhp-db`'s `config.toml`; the file must contain PEM certificates. The system trust store remains available. Restart `nhp-db` after changing either setting.

For an intentionally plaintext storage endpoint, set `StorageUploadScheme = "http"` in `config.toml` and restart. This preserves compatibility for deployments that consciously use HTTP, but upload contents and signatures then travel over plaintext. Leaving the setting absent selects HTTPS. Accepted values are `https` and `http`; redirects are not followed.

This setting affects the storage upload HTTP connection only. It does not change the NHP UDP handshake or other HTTP clients.
