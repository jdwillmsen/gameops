package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
)

func TestAParkedUnitLeavesAndDoesNotReconnect(t *testing.T) {
	sw := drain.Open("", nil)
	ctx, cancel := context.WithCancel(context.Background())
	var joins atomic.Int32
	inWorld := make(chan struct{}, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runConnectLoop(ctx,
			loopOptions{minDelay: time.Millisecond, maxDelay: time.Millisecond, after: time.After},
			sw,
			func(ctx context.Context, spawned func()) error {
				joins.Add(1)
				spawned()
				inWorld <- struct{}{}
				<-ctx.Done()
				return nil
			},
			func() {},
			discardLog{},
		)
	}()
	<-inWorld
	sw.Apply(drain.Leave)
	time.Sleep(50 * time.Millisecond)
	if n := joins.Load(); n != 1 {
		t.Fatalf("joins = %d, a parked unit went back", n)
	}
	cancel()
	<-done
}
