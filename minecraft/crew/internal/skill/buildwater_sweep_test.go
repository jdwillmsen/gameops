package skill

import (
	"context"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var updatePools = flag.Bool("update-pools", false, "rewrite testdata/pool_sweep.txt")

const poolBaseline = "testdata/pool_sweep.txt"

// sweepPool builds the random pool of a seed: sizes, depth, height off the
// ground, rim, islands and clutter. ok is false for a seed with no water.
func sweepPool(t *testing.T, seed int, journal bool) (done, ok bool) {
	rng := rand.New(rand.NewSource(int64(seed)))
	w := flatWorld(30)
	w.fill("air", 0, 1, 0, 29, 12, 29)
	sx, sz := int32(1+rng.Intn(9)), int32(1+rng.Intn(9))
	if rng.Intn(3) == 0 {
		sx = 1
	}
	depth := int32(1)
	if rng.Intn(5) == 0 {
		depth = 2
	}
	elev := int32(0)
	if rng.Intn(3) == 0 {
		elev = int32(1 + rng.Intn(4))
	}
	rim := depth
	if rng.Intn(4) == 0 {
		rim += int32(1 + rng.Intn(2))
	}
	thick := int32(1)
	if rng.Intn(4) == 0 {
		thick = int32(2 + rng.Intn(3))
	}
	prebuilt := rng.Intn(3) == 0
	holes := rng.Intn(3) == 0
	islands := rng.Intn(5) == 0
	x0, z0 := int32(9), int32(9)
	var solid, water []BuildCell
	add := func(y, x, z int32) {
		p := protocol.BlockPos{x, y, z}
		solid = append(solid, BuildCell{Pos: p, Block: "stone"})
		if prebuilt {
			w[p] = "stone"
		}
	}
	for y := int32(1); y <= elev+rim; y++ {
		for x := x0 - thick; x < x0+sx+thick; x++ {
			for z := z0 - thick; z < z0+sz+thick; z++ {
				inside := x >= x0 && x < x0+sx && z >= z0 && z < z0+sz
				switch {
				case y <= elev:
					add(y, x, z)
				case inside:
					if islands && rng.Intn(10) == 0 {
						add(y, x, z)
					} else if y <= elev+depth {
						water = append(water, BuildCell{Pos: protocol.BlockPos{x, y, z}, Block: "water"})
					}
				default:
					// a gap in the rim above the water line is a way in
					if holes && y > elev+depth && rng.Intn(4) == 0 {
						continue
					}
					add(y, x, z)
				}
			}
		}
	}
	if rng.Intn(3) == 0 {
		rng.Shuffle(len(water), func(i, j int) { water[i], water[j] = water[j], water[i] })
	}
	for i := rng.Intn(4) * rng.Intn(8); i > 0; i-- {
		x, z := int32(rng.Intn(24)+2), int32(rng.Intn(24)+2)
		if x >= x0-thick && x < x0+sx+thick && z >= z0-thick && z < z0+sz+thick {
			continue
		}
		for y := int32(1); y <= int32(1+rng.Intn(3)); y++ {
			w[protocol.BlockPos{x, y, z}] = "stone"
		}
	}
	if len(water) == 0 {
		return false, false
	}
	var fx, fz int32
	for {
		fx, fz = int32(rng.Intn(24)+2), int32(rng.Intn(24)+2)
		if w[protocol.BlockPos{fx, 1, fz}] == "air" && w[protocol.BlockPos{fx, 2, fz}] == "air" {
			break
		}
	}
	return buildPool(t, w, [3]float32{float32(fx), 1, float32(fz)}, append(solid, water...), journal), true
}

func buildPool(t *testing.T, w simWorld, start [3]float32, cells []BuildCell, journal bool) bool {
	r := creativeRig(t, w, start[0], start[1], start[2])
	r.goCreative()
	var opts []Option
	if journal {
		opts = append(opts, WithScaffold(record(t)))
	}
	b := NewBuild(w, r.self, BuildSpec{Cells: cells}, opts...)
	st := Running
	for i := 0; i < 60000 && st == Running; i++ {
		st, _ = b.Step(context.Background(), r)
	}
	return st == Done
}

// poolSample is the step between the seeds every run builds, which keeps the
// sweep to what CI has time for.
const poolSample = 100

// sweptSeeds are the seeds of the sweep from from up to to, every step-th one.
func sweptSeeds(from, to, step int) []int {
	var seeds []int
	for seed := from; seed < to; seed += step {
		if seed <= 810 || seed >= 5000 {
			seeds = append(seeds, seed)
		}
	}
	return seeds
}

// A change to how water is poured tends to finish some pools and lose others,
// so each pool that does not finish is listed and no other may join it. Every
// run builds a fixed sample. The whole sweep takes minutes without the race
// detector: set POOL_SWEEP=1 to run it, or split it with POOL_SWEEP=<from>:<to>.
func TestPoolSweep(t *testing.T) {
	span := os.Getenv("POOL_SWEEP")
	from, to, step := 0, 5600, 1
	switch {
	case span == "":
		step = poolSample
	case span != "1":
		if _, err := fmt.Sscanf(span, "%d:%d", &from, &to); err != nil {
			t.Fatalf("POOL_SWEEP=%q: want 1 or <from>:<to>", span)
		}
	}
	if *updatePools && span != "1" {
		t.Fatal("-update-pools needs POOL_SWEEP=1")
	}
	known := readPools(t)
	unfinished := map[bool][]int{}
	for _, journal := range []bool{false, true} {
		for _, seed := range sweptSeeds(from, to, step) {
			done, ok := sweepPool(t, seed, journal)
			if !ok {
				continue
			}
			was := slices.Contains(known[journal], seed)
			if !done {
				unfinished[journal] = append(unfinished[journal], seed)
			}
			if *updatePools {
				continue
			}
			if !done && !was {
				t.Errorf("seed %d, journal %v: finished before and does not now", seed, journal)
			}
			if done && was {
				t.Errorf("seed %d, journal %v: finishes now, rewrite the list with -update-pools", seed, journal)
			}
		}
	}
	if *updatePools {
		writePools(t, unfinished)
	}
}

// readPools lists the seeds that do not finish, by whether a journal is kept.
func readPools(t *testing.T) map[bool][]int {
	raw, err := os.ReadFile(poolBaseline)
	if err != nil {
		if *updatePools {
			return nil
		}
		t.Fatal(err)
	}
	known := map[bool][]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(line, "#") {
			continue
		}
		journal := fields[0] == "journal=true"
		for _, f := range fields[1:] {
			seed, err := strconv.Atoi(f)
			if err != nil {
				t.Fatalf("%s: %v", poolBaseline, err)
			}
			known[journal] = append(known[journal], seed)
		}
	}
	return known
}

func writePools(t *testing.T, unfinished map[bool][]int) {
	var out strings.Builder
	out.WriteString("# Seeds of TestPoolSweep that do not finish. Rewrite with -update-pools.\n")
	for _, journal := range []bool{false, true} {
		for row := range slices.Chunk(unfinished[journal], 16) {
			fmt.Fprintf(&out, "journal=%v", journal)
			for _, seed := range row {
				fmt.Fprintf(&out, " %d", seed)
			}
			out.WriteString("\n")
		}
	}
	if err := os.WriteFile(poolBaseline, []byte(out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A few pools of the sweep cheap enough for every run. The first ones finish
// only by working on past the first cell they would have failed on.
func TestBuildFinishesSweptPools(t *testing.T) {
	for _, p := range []struct {
		seed    int
		journal bool
	}{{10, false}, {171, false}, {171, true}, {767, false}, {5133, false}, {5285, false}, {5328, false}, {275, true}, {5405, true}} {
		if done, ok := sweepPool(t, p.seed, p.journal); !ok || !done {
			t.Errorf("seed %d, journal %v: water=%v finished=%v", p.seed, p.journal, ok, done)
		}
	}
}

// The pools the sweep does not cover by seed: a long one raised off the ground,
// from opposite corners.
func TestBuildPoursARaisedLongPool(t *testing.T) {
	for _, start := range [][3]float32{{3, 1, 3}, {24, 1, 24}} {
		for _, journal := range []bool{false, true} {
			w := flatWorld(30)
			w.fill("air", 0, 1, 0, 29, 12, 29)
			var solid, water []BuildCell
			for y := int32(1); y <= 2; y++ {
				for x := int32(8); x <= 12; x++ {
					for z := int32(8); z <= 18; z++ {
						p := protocol.BlockPos{x, y, z}
						if y == 2 && x > 8 && x < 12 && z > 8 && z < 18 {
							water = append(water, BuildCell{Pos: p, Block: "water"})
							continue
						}
						solid = append(solid, BuildCell{Pos: p, Block: "stone"})
					}
				}
			}
			if !buildPool(t, w, start, append(solid, water...), journal) {
				t.Errorf("not finished from %v, journal %v", start, journal)
			}
		}
	}
}
