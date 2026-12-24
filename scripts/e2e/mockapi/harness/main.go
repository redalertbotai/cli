// Command harness serves the mock API on loopback with an already COMPLETED
// analysis (CRITICAL, HIGH and LOW findings plus one SCA entry), so scan flows
// can be exercised without Docker. It never binds a public address.
package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"e2emockapi/mockserver"
)

const defaultAddr = "127.0.0.1:18080"

func main() {
	if err := run(); err != nil {
		log.Printf("harness: %v", err)
		os.Exit(1)
	}
}

func run() error {
	addr := envOr("MOCK_ADDR", defaultAddr)
	if err := requireLoopback(addr); err != nil {
		return err
	}
	handler, err := newHandler()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("harness listening on %s", addr)
	return mockserver.Serve(ctx, addr, handler)
}

// newHandler builds the mock with the seeded completed analyses shared with
// the Docker mock used by CI.
func newHandler() (http.Handler, error) {
	srv, err := mockserver.NewSeeded()
	if err != nil {
		return nil, fmt.Errorf("seed harness state: %w", err)
	}
	return srv.Handler(), nil
}

func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parse MOCK_ADDR: %w", err)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
		return nil
	default:
		return fmt.Errorf("harness must bind to loopback, got host %q", host)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
