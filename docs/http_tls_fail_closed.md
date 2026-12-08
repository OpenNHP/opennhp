# Refuse plaintext when HTTPS certificates are unavailable

The `nhp-server` and `nhp-ac` HTTP listeners previously treated `EnableTLS = true` as a preference: if either certificate file was missing, startup fell through to plaintext HTTP. For `nhp-server`, that can expose the DHP storage API. The AC listener binds to loopback, but its configured HTTPS guarantee was also false.

Both listeners now load and validate the certificate and key before starting. Missing, unreadable, malformed, mismatched, expired, or not-yet-valid files make initial daemon startup fail with a certificate error. A reload that attempts to start a listener with an unusable pair is logged and leaves that listener down. `EnableTLS = false` still selects HTTP. This changes startup behavior, with no per-request cost.

If the files change between validation and the listener opening, HTTPS startup can still fail asynchronously. It will not fall back to HTTP.
An already running listener is not restarted just because the config file changes; its certificate remains in use until the HTTP listener is restarted.
