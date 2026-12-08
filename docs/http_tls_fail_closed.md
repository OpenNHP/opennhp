# Refuse plaintext when HTTPS certificates are unavailable

The `nhp-server` and `nhp-ac` HTTP listeners previously treated `EnableTLS = true` as a preference: if either certificate file was missing, startup fell through to plaintext HTTP. For `nhp-server`, this can expose the DHP storage API. The AC listener binds to loopback, but its configured HTTPS guarantee was also false.

Both listeners now load the certificate and matching key before binding. An unusable pair leaves that HTTP listener down and produces a critical log message. The core UDP daemon continues. In particular, a missing AC HTTP certificate no longer stops the AC and cleans up its XDP filter. `EnableTLS = false` still explicitly selects HTTP; `EnableHttp = false` still disables the listener. No per-request work is added.

The loaded certificate is reused by the TLS listener, so changing or removing its files after startup does not create a second-read failure. As before, certificate renewal requires restarting the HTTP listener. Certificate validity dates are left to verifying clients and are not checked as a startup policy by this change.

When metrics are enabled, `/healthz` continues to return HTTP 200 while the UDP daemon is running. Its JSON now includes `http_listener` with `disabled`, `running`, or `failed`, so an operator can distinguish an intentional disable from a listener failure without using daemon liveness to trigger a restart. The listener state describes the local TCP service; it does not test whether clients trust the certificate. A failed listener can be retried by reloading `http.toml` or restarting the daemon after fixing the certificate.

The checked-in server, AC, and Docker `http.toml` samples set `EnableTLS = true` but do not include the referenced certificate files. Deployments relying on the old plaintext fallback will keep their UDP service and AC network protection, but their HTTP features will be unavailable until they provision a valid certificate/key pair or explicitly choose `EnableTLS = false` where plaintext is intentional. Check the critical startup log and, if enabled, the `http_listener` health field during migration.
