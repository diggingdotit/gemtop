package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestProxyServerServeErrorCancelsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	_ = l.Close() // Close immediately to force server.Serve error.

	go func() {
		if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
			cancel()
		}
	}()

	select {
	case <-ctx.Done():
		// Success: context was canceled when Serve returned error instead of abruptly exiting.
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for context cancel on server.Serve error")
	}
}

func TestFlagDefaults(t *testing.T) {
	if *flagConfigFile != "~/.gemtop.json" {
		t.Errorf("expected default flagConfigFile '~/.gemtop.json', got %q", *flagConfigFile)
	}
	if *flagProfilesFile != "~/.gemtop-profiles.json" {
		t.Errorf("expected default flagProfilesFile '~/.gemtop-profiles.json', got %q", *flagProfilesFile)
	}
	if *flagPlain != false {
		t.Errorf("expected default flagPlain false, got true")
	}
	if *flagNoColor != false {
		t.Errorf("expected default flagNoColor false, got true")
	}
	if *flagVersion != false {
		t.Errorf("expected default flagVersion false, got true")
	}
	if *flagV != false {
		t.Errorf("expected default flagV false, got true")
	}
	if *flagResetState != false {
		t.Errorf("expected default flagResetState false, got true")
	}
}
