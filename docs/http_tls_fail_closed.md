# Refuse plaintext when HTTPS certificates are unavailable

The `nhp-server` and `nhp-ac` HTTP listeners previously treated `EnableTLS = true` as a preference: if either certificate file was missing, startup fell through to plaintext HTTP. For `nhp-server`, that can expose the DHP storage API. The AC listener binds to loopback, but its configured HTTPS guarantee was also false.

Both listeners now load and validate the certificate and key before starting. Missing, unreadable, malformed, mismatched, expired, or not-yet-valid files cause a startup error. `EnableTLS = false` still selects HTTP. This changes startup behavior, with no per-request cost.

If the files change between validation and the listener opening, HTTPS startup can still fail asynchronously. It will not fall back to HTTP.
