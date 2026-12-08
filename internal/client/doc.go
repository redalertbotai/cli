// Package client is the only HTTP transport of red-alert-bot-cli. It talks to
// the Red Alert Bot API over HTTP/2, injects the Authorization, X-Request-Id
// and User-Agent headers, and enforces the HTTPS endpoint policy. All network
// I/O goes through the injected HTTPDoer, so tests run fully offline.
package client
