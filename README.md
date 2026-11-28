# adminkit

Go SDK for the Infinverse Console Admin API (contract v1). Zero external dependencies (Go standard library only).

## Install

```sh
go get github.com/infinverse/adminkit@latest
```

## Overview

- **Token verification (`Verifier`)**: Verifies short-lived Ed25519 request-bound tokens (`typ: console-admin+jwt`, `aud`, `iss`, `exp`, `htm`, `htu`, single-use `jti`) against Console JWKS.
- **Admin HTTP server (`Server`)**: Serves `/admin/v1/*` on an internal port (`:8081`) with automatic permission checks and RFC 9457 Problem Details responses.
- **Manifest & validation (`Manifest`)**: Typed schema and startup validation (`m.Validate()`) for resources, user pages, restrictions, roles, settings, announcements, and analytics.
- **Ops helpers (`Ops`)**: Standard PostgreSQL persistence and handlers for restrictions, roles, remote settings, announcements, and daily active analytics.
