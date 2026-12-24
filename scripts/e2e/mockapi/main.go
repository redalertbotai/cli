// Command mockapi runs the stateful mock of the Red Alert Bot CLI API for
// black-box E2E tests. It listens on MOCK_ADDR (default 127.0.0.1:18080).
//
// Scenario switches, read once at startup (set exactly one, or arm at runtime
// through POST /_mock/control): MOCK_401=1, MOCK_429=1, MOCK_422=1.
//
// "mockapi healthcheck" probes /_mock/requests on the loopback port and exits
// 0 when it answers 200; it is used by the container healthcheck.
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
	"time"

	"e2emockapi/mockserver"
)

const defaultAddr = "127.0.0.1:18080"

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Printf("mockapi: %v", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	addr := envOr("MOCK_ADDR", defaultAddr)
	if len(args) == 1 && args[0] == "healthcheck" {
		return healthcheck(addr)
	}
	if len(args) != 0 {
		return fmt.Errorf("unknown arguments")
	}

	srv, err := mockserver.NewSeeded()
	if err != nil {
		return err
	}
	if err := armFromEnv(srv, os.Getenv); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("mock api listening on %s", addr)
	return mockserver.Serve(ctx, addr, srv.Handler())
}

// armFromEnv applies at most one scenario switch from the environment.
func armFromEnv(srv *mockserver.Server, get func(string) string) error {
	armed := 0
	for env, mode := range map[string]string{
		"MOCK_401": mockserver.Mode401,
		"MOCK_429": mockserver.Mode429,
		"MOCK_422": mockserver.Mode422,
	} {
		if get(env) != "1" {
			continue
		}
		armed++
		if armed > 1 {
			return fmt.Errorf("only one of MOCK_401, MOCK_429, MOCK_422 may be set")
		}
		if err := srv.Arm(mode, 0, 0); err != nil {
			return fmt.Errorf("arm %s: %w", env, err)
		}
	}
	return nil
}

func healthcheck(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parse MOCK_ADDR: %w", err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/_mock/requests")
	if err != nil {
		return fmt.Errorf("healthcheck request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck status %d", resp.StatusCode)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
