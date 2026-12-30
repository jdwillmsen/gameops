// Package chestclaim is the contract between crew-control and a unit for
// sharing chests: each unit's protected stock, and the lease that lets one
// unit at a time spend what is not protected.
//
// Units work chests in the game themselves, so nothing here can stop a unit.
// crew-control says how much of each item to leave behind and the unit obeys.
package chestclaim

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"time"
)

const (
	// MaxUnseen is how long a claim outlives the last sight of its unit.
	MaxUnseen = 24 * time.Hour
	// LeaseTTL bounds a chest visit, so that a unit that dies with a chest
	// open does not shut the others out of it.
	LeaseTTL = 30 * time.Second

	// MaxAmount is what a double chest of full stacks holds.
	MaxAmount = 54 * 64
	MaxItems  = 64

	ProtectionOn  = "on"
	ProtectionOff = "off"
)

// ErrOff says the schema has nowhere to keep claims, so none can exist. It is
// never used for a database that merely cannot be reached.
var ErrOff = errors.New("chestclaim: protection is not available")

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

// Delta is what a visit did to the unit's claim. Stored raises it, up to Keep,
// and Taken lowers it.
type Delta struct {
	Taken  map[string]int `json:"taken,omitempty"`
	Stored map[string]int `json:"stored,omitempty"`
	Keep   map[string]int `json:"keep,omitempty"`
}

type Store interface {
	// Begin leases the chest to the visiting unit and returns what it must
	// leave there: the sum of the live claims of every other unit not in gone.
	// busy means another unit holds the lease and nothing was changed. The
	// lease and the read are one transaction.
	Begin(ctx context.Context, v Visit, now time.Time, gone []string) (floor map[string]int, busy bool, err error)
	// End applies d to the unit's claim and gives up its lease. It works
	// without a lease, since a slow visit may have outlived it.
	End(ctx context.Context, v Visit, now time.Time, d Delta) error
	// Renew records that the unit was seen. An expired claim stays expired.
	Renew(ctx context.Context, world, unit string, now time.Time) error
	// Release drops everything the unit holds.
	Release(ctx context.Context, world, unit string) error
	// Sweep drops expired claims and leases.
	Sweep(ctx context.Context, now time.Time) error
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
func Live(renewed, now time.Time) bool { return now.Sub(renewed) < MaxUnseen }
