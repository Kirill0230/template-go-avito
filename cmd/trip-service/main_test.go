package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestShutdownBudgetExpiresWithCleanupStillRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	go func() {
		<-started
		cancel()
	}()

	err := withinShutdownBudget(ctx, func() error {
		close(started)
		<-release
		return nil
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "shutdown budget exhausted") {
		t.Fatalf("unexpected shutdown result: %v", err)
	}
}
