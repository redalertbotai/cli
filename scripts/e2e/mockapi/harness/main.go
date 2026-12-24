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

const (
	defaultAddr = "127.0.0.1:18080"
	// seededAnalysisUUID is the analysis that is COMPLETED on its first poll.
	// It is outside the 00000000-... range used for submissions.
	seededAnalysisUUID = "11111111-1111-4111-8111-111111111111"
	// seededGoUncoveredUUID is COMPLETED on its first poll with SCA status ok
	// for an uncovered Go ecosystem and no dependencies.
	seededGoUncoveredUUID = "22222222-2222-4222-8222-222222222223"
)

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

// newHandler builds the mock with the seeded completed analyses.
func newHandler() (http.Handler, error) {
	srv := mockserver.New()
	if err := srv.SeedCompleted(seededAnalysisUUID); err != nil {
		return nil, fmt.Errorf("seed harness state: %w", err)
	}
	if err := srv.SeedCompletedGoUncovered(seededGoUncoveredUUID); err != nil {
		return nil, fmt.Errorf("seed harness go state: %w", err)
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
