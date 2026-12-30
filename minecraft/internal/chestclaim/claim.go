// Package chestclaim is the contract between crew-control and a unit for
// sharing chests: each unit's protected stock, and the lease that lets one
// unit at a time spend what is not protected.
//
// Units work chests in the game themselves, so nothing here can stop a unit.
// crew-control says how much of each item to leave behind and the unit obeys.
package chestclaim

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const (
	// MaxUnseen is how long a claim outlives the last sight of its unit.
	MaxUnseen = 24 * time.Hour
	// Slack covers the lag between a unit being seen and its claim being
	// renewed, so that one back just inside the day does not lose it.
	Slack = time.Minute
	// MaxGap is the longest silence that is still watching. Past it nobody
	// was there to see a unit, so the time does not count against one.
	MaxGap = 2 * time.Minute
	// Grace is what every claim has left, at the least, after a start or a
	// gap, for its unit to be seen again.
	Grace = 15 * time.Minute

	// LeaseTTL bounds a chest visit, so that a unit that dies with a chest
	// open does not shut the others out of it.
	LeaseTTL = 90 * time.Second

	// MaxAmount is what a double chest of full stacks holds.
	MaxAmount = 54 * 64
	MaxItems  = 64
	// MaxUnitClaims bounds how many chest and item pairs one unit holds.
	MaxUnitClaims = 256

	ProtectionOn  = "on"
	ProtectionOff = "off"

	// RouteHeader is on every answer of the chest routes. Without it a 404 is
	// a controller that has no such routes; with it, one that will not say.
	RouteHeader = "X-Crew-Chests"
	// Capability is what a unit that leaves others' stock alone says it can do.
	Capability = "shared_chests"
)

// ErrOff says the schema has nowhere to keep claims, so none can exist. It is
// never used for a database that merely cannot be reached.
var ErrOff = errors.New("chestclaim: protection is not available")

// ErrFull says a report was applied but for the new claims that would have
// taken the unit past MaxUnitClaims: what they were for is unprotected.
var ErrFull = errors.New("chestclaim: the unit is at its bound of claims")

var itemRE = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

type Pos struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}

// ID is derived from the position alone, so that a claim survives its ledger
// place being renamed, re-seeded or deleted.
func (p Pos) ID() string {
	c := func(v int) string {
		if v < 0 {
			return "m" + strconv.Itoa(-v)
		}
		return strconv.Itoa(v)
	}
	return "chest-" + c(p.X) + "-" + c(p.Y) + "-" + c(p.Z)
}

type Visit struct {
	World string
	Chest Pos
	Unit  string
}

// Report is what a visit did. A nil map says the unit cannot tell, which is
// not the same as an empty one.
type Report struct {
	// Visit is the id Begin gave. A report is applied once, and only while
	// that visit still holds the chest.
	Visit string `json:"visit"`
	// Found is the chest's whole contents as the unit found it on opening.
	// What it held afterwards is worked out from what the unit moved, since a
	// client is not told of every change its own requests make.
	Found map[string]int `json:"found"`
	// Taken and Stored are what the unit itself moved.
	Taken  map[string]int `json:"taken,omitempty"`
	Stored map[string]int `json:"stored,omitempty"`
	// Keep is the most the unit protects of each item.
	Keep map[string]int `json:"keep"`
}

// Grant is the answer to a unit asking for a chest.
type Grant struct {
	// Busy means another unit holds the chest and nothing was changed.
	Busy  bool
	Visit string
	// Floor is what the unit must leave: the sum of the live claims of every
	// other unit not gone.
	Floor map[string]int
}

type Store interface {
	// Begin leases the chest to the visiting unit. The lease and the read of
	// the floor are one transaction.
	Begin(ctx context.Context, v Visit, now time.Time, gone []string) (Grant, error)
	// End applies r to the chest's claims and gives up the lease, in one
	// transaction. A repeat, or a report from a visit that no longer holds
	// the chest, changes nothing and is no error.
	End(ctx context.Context, v Visit, now time.Time, gone []string, r Report) error
	// Declare lowers the unit's claims in every chest to what it now keeps.
	Declare(ctx context.Context, world, unit string, now time.Time, keep map[string]int) error
	// Tend renews the claims of the units seen, drops those of the units
	// released and whatever has expired, and records that it was watching. It
	// is all or nothing.
	Tend(ctx context.Context, world string, now time.Time, seen, released []string) error
}

// NewVisitID returns an id no other visit has had.
func NewVisitID() string {
	var b [16]byte
	// Read never fails.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Clean drops what a store could not hold, so that one odd entry does not
// cost a report the rest.
func Clean(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for item, n := range m {
		if len(out) < MaxItems && itemRE.MatchString(item) && n > 0 {
			out[item] = min(n, MaxAmount)
		}
	}
	return out
}

// Live reports whether a claim last renewed at renewed still counts.
func Live(renewed, now time.Time) bool { return now.Sub(renewed) < MaxUnseen+Slack }

// Resumed is when a claim counts as renewed once watching starts again at now,
// having stopped at watched. It is meant for claims live at watched.
func Resumed(renewed, watched, now time.Time) time.Time {
	at := renewed.Add(now.Sub(watched))
	if least := now.Add(Grace - MaxUnseen - Slack); at.Before(least) {
		at = least
	}
	if at.After(now) {
		at = now
	}
	return at
}

// Holdings is the live claims on one chest, by unit and then item.
type Holdings map[string]map[string]int

func (h Holdings) others(unit, item string, gone []string) (sum int) {
	for u, items := range h {
		if u != unit && !slices.Contains(gone, u) {
			sum += items[item]
		}
	}
	return sum
}

// fit shrinks claims until none adds up to more than the chest holds, each in
// proportion and rounded down.
func (h Holdings) fit(holds map[string]int, gone []string) {
	sums := map[string]int{}
	for unit, items := range h {
		if !slices.Contains(gone, unit) {
			for item, n := range items {
				sums[item] += n
			}
		}
	}
	for unit, items := range h {
		if slices.Contains(gone, unit) {
			continue
		}
		for item, n := range items {
			if have := holds[item]; sums[item] > have {
				items[item] = n * have / sums[item]
			}
		}
	}
}

// Settle applies unit's report to the claims on a chest, in place. What had
// gone before the visit is everyone's loss. What the unit took comes out of
// the free stock first and out of its own claim only when that runs short.
func (h Holdings) Settle(unit string, gone []string, r Report) {
	mine := h[unit]
	if mine == nil {
		mine = map[string]int{}
		h[unit] = mine
	}
	if r.Found != nil {
		found := Clean(r.Found)
		h.fit(found, gone)
		for item, n := range Clean(r.Taken) {
			if mine[item] > 0 {
				mine[item] = min(mine[item], max(found[item]-n-h.others(unit, item, gone), 0))
			}
		}
	}
	keep := Clean(r.Keep)
	for item, n := range Clean(r.Stored) {
		if keep[item] > 0 {
			mine[item] += n
		}
	}
	if r.Keep != nil {
		for item, n := range mine {
			mine[item] = min(n, keep[item])
		}
	}
}
