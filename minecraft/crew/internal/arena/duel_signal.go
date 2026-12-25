package arena

import (
	"errors"
	"fmt"
	"time"
)

const (
	// duelSignalTTL is how long the squads hold a start signal nobody renews.
	// It mirrors the squad service's own lifetime, which is not exported.
	duelSignalTTL = 45 * time.Second
	// duelSignalOld is the age past which the signal is renewed ahead of a
	// console command instead of waiting for the next poll. It is above
	// MaxDuelPoll, so a round with a prompt console sends nothing extra.
	duelSignalOld = duelSignalTTL / 2
)

// ErrDuelSignalLapsed ends a round in which the units may have stopped
// fighting because the start signal ran out. Whatever was seen of them after
// that says nothing about either side, so the round is not scored.
var ErrDuelSignalLapsed = errors.New("arena: the duel's start signal lapsed")

// signalLease follows a start signal its receivers drop unless it is renewed.
type signalLease struct {
	now func() time.Time
	// sent is when the newest send to reach every receiver was begun. They
	// count from its arrival, so an age read from here is never short.
	sent time.Time
	// worst is the longest a renewal has taken to follow the one before it.
	worst time.Duration
}

// lapsingPolicy is a TargetPolicy whose start signal lapses. A policy that is
// not one, such as one that only tags, holds its signal until Disarm.
type lapsingPolicy interface {
	startSignal() *signalLease
}

func (l *signalLease) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *signalLease) reset() { l.sent, l.worst = time.Time{}, 0 }

// renewed records a send, begun at began, that has now reached every receiver.
func (l *signalLease) renewed(began time.Time) {
	l.worst = l.longest()
	l.sent = began
}

func (l *signalLease) age() time.Duration {
	if l.sent.IsZero() {
		return 0
	}
	return l.clock().Sub(l.sent)
}

// longest is the longest the receivers may have gone without a renewal, the
// stretch now running included.
func (l *signalLease) longest() time.Duration { return max(l.worst, l.age()) }

// signalKeeper renews a running round's start signal between console commands,
// so that a slow console cannot hold the next poll's beat back until the
// signal has lapsed. It is used from the duel's goroutine only.
type signalKeeper struct {
	Console
	logf func(string, ...any)
	// lease is nil when the policy's signal does not lapse.
	lease *signalLease
	// beat is set only while a round's signal is in force.
	beat func() error
}

func (k *signalKeeper) Exec(cmd string) (string, error) {
	k.keep()
	return k.Console.Exec(cmd)
}

func (k *signalKeeper) keep() {
	// Renewing a lapsed signal would set the units fighting again in a round
	// that is already lost.
	if k.beat == nil || k.lease.age() < duelSignalOld || k.lapsed() != nil {
		return
	}
	if err := k.beat(); err != nil {
		k.logf("arena: duel heartbeat failed: %v", err)
	}
}

// lapsed says whether the signal has run out at any time since it was sent.
func (k *signalKeeper) lapsed() error {
	if k.lease == nil {
		return nil
	}
	if gap := k.lease.longest(); gap >= duelSignalTTL {
		return fmt.Errorf("%w: unrenewed for %s, and the squads drop it after %s",
			ErrDuelSignalLapsed, gap.Round(time.Second), duelSignalTTL)
	}
	return nil
}
