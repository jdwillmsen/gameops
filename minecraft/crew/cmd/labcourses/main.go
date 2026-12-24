// Command labcourses prints the console commands that build a crew lab test
// field: the work-yard grounds east of the spawn hub, the physics, shapes
// and pad courses west of it, the tree field beyond the courses, the works
// field north of the grounds, the hub's name-tag signs, the Colosseum arena,
// or the gallery of every blueprint. It also imports Bedrock structures into crew blueprints and prints
// the commands that stamp a named blueprint — embedded in the binary, so no
// checkout is needed — at a spot and rotation. lab/courses.sh and
// lab/arena.sh feed the output to a server; labcourses arena-layout prints
// the pen, gate and start coordinates as JSON for the arena director.
//
// usage: labcourses grounds|courses|trees|works|signs|arena|gallery
//
//	labcourses arena-layout
//	labcourses gallery-checks
//	labcourses blueprint-import [-o <dir>] <file.mcstructure> <name> <kind>
//	labcourses blueprint <name> <x> <z> [0|90|180|270]
//	labcourses -o <dir> <field>...
//
// Output starts with "# area x0 z0 x1 z1" lines, the ticking areas the
// commands need loaded, followed by one command per line.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/jdwillmsen/gameops/minecraft/crew/blueprints"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/blueprint"
)

type course struct {
	build func(*builder)
	areas func() []box
}

var courses = map[string]course{
	"grounds":  {buildGrounds, groundsAreas},
	"courses":  {buildCourses, coursesAreas},
	"trees":    {buildTrees, treesAreas},
	"works":    {buildWorks, worksAreas},
	"fixtures": {buildFixtures, fixturesAreas},
	"signs":    {buildSigns, signsAreas},
	"arena":    {buildArena, arenaAreas},
	"gallery":  {buildGallery, galleryAreas},
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "blueprint-import" {
		var pos []string
		outDir := ""
		args := os.Args[2:]
		for i := 0; i < len(args); i++ {
			if args[i] == "-o" {
				if i+1 == len(args) {
					usage("usage: labcourses blueprint-import [-o <dir>] <file.mcstructure> <name> <kind>")
				}
				outDir = args[i+1]
				i++
				continue
			}
			pos = append(pos, args[i])
		}
		if len(pos) != 3 {
			usage("usage: labcourses blueprint-import [-o <dir>] <file.mcstructure> <name> <kind>")
		}
		if outDir == "" {
			outDir = "minecraft/crew/blueprints"
			// The default only exists inside a checkout; refuse to sprout
			// a stray minecraft/ tree from some other directory.
			if _, err := os.Stat(outDir); err != nil {
				fail("labcourses: blueprint output directory " + outDir + " does not exist; run from the repository root or pass -o <dir>")
			}
		}
		bp, err := blueprint.Import(pos[0], pos[1], pos[2])
		if err != nil {
			fail("labcourses: " + err.Error())
		}
		warn(bp)
		data, err := json.MarshalIndent(bp, "", "  ")
		if err != nil {
			fail("labcourses: " + err.Error())
		}
		if err = os.MkdirAll(outDir, 0755); err != nil {
			fail("labcourses: " + err.Error())
		}
		if err = os.WriteFile(filepath.Join(outDir, bp.Name+".json"), append(data, '\n'), 0644); err != nil {
			fail("labcourses: " + err.Error())
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "blueprint" {
		if len(os.Args) != 5 && len(os.Args) != 6 {
			usage("usage: labcourses blueprint <name> <x> <z> [rot 0|90|180|270]")
		}
		bp, err := blueprint.LoadFS(blueprints.Files, os.Args[2]+".json")
		if err != nil {
			fail("labcourses: " + err.Error())
		}
		warn(bp)
		x, err := strconv.Atoi(os.Args[3])
		if err != nil {
			usage("labcourses: invalid x coordinate")
		}
		z, err := strconv.Atoi(os.Args[4])
		if err != nil {
			usage("labcourses: invalid z coordinate")
		}
		rot := 0
		if len(os.Args) == 6 {
			rot, err = strconv.Atoi(os.Args[5])
			if err != nil {
				usage("labcourses: invalid rotation")
			}
		}
		if rot != 0 && rot != 90 && rot != 180 && rot != 270 {
			usage("labcourses: rotation must be 0, 90, 180 or 270")
		}
		printBlueprint(bp, x, z, rot)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "arena-layout" {
		if len(os.Args) != 2 {
			usage("usage: labcourses arena-layout")
		}
		data, err := json.MarshalIndent(arenaLayout(), "", "  ")
		if err != nil {
			fail("labcourses: " + err.Error())
		}
		fmt.Println(string(data))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "gallery-checks" {
		if len(os.Args) != 2 {
			usage("usage: labcourses gallery-checks")
		}
		if err := printGalleryChecks(os.Stdout); err != nil {
			fail("labcourses: " + err.Error())
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "-o" {
		os.Exit(writePlans(os.Args[2:]))
	}
	if len(os.Args) != 2 {
		usage("usage: labcourses grounds|courses|trees|works|fixtures|signs|arena|gallery|arena-layout|blueprint <name> <x> <z> [rot]|blueprint-import [-o <dir>] <file> <name> <kind>|-o <dir> <field>...")
	}
	c, ok := courses[os.Args[1]]
	if !ok {
		usage(fmt.Sprintf("labcourses: unknown field %q (want grounds, courses, trees, works, fixtures, signs, arena or gallery)", os.Args[1]))
	}
	if err := render(os.Stdout, c); err != nil {
		fmt.Fprintln(os.Stderr, "labcourses:", err)
		os.Exit(1)
	}
}

// fail reports a runtime failure — load, import, IO — with exit code 1;
// usage keeps exit code 2 for a malformed command line, so scripts can
// tell a broken run from a broken invocation.
func fail(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }

func usage(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(2) }

func warn(bp *blueprint.Blueprint) {
	for _, w := range bp.Warnings() {
		fmt.Fprintf(os.Stderr, "warning: %s: %s\n", bp.Name, w)
	}
}
