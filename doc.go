// Package adminkit implements the Infinverse Console Admin API (contract v1) for Go backends:
// Ed25519 request-bound JWT verification via JWKS, internal admin HTTP server, Manifest schema
// and validation, cursor/filter/input helpers, and ops tables (restrictions, roles, settings,
// announcements, analytics).
//
// Pure Go standard library with zero external dependencies:
//
//	go get github.com/infinverse/adminkit@latest
package adminkit

const Contract = 1
