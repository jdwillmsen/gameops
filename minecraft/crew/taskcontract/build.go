// Package taskcontract holds the task shapes that crew-control validates and a
// crew unit parses, so the two cannot drift apart. crew-control lists this
// directory in its depends, so a change here runs both components' tests.
package taskcontract

// BuildBlueprint is the build_blueprint body. P is each side's position type.
type BuildBlueprint[P any] struct {
	Template  string `json:"template"`
	Blueprint string `json:"blueprint"`
	At        *P     `json:"at"`
	Rotation  int    `json:"rotation"`
	DryRun    bool   `json:"dry_run"`
	Materials *P     `json:"materials"`
}

// Case is a body both sides must treat the same way.
type Case struct {
	Name, Body string
	OK         bool
}

const build = `{"template":"build_blueprint","blueprint":"small_house","at":{"x":0,"y":64,"z":0}`

// BuildCases are run by both sides' tests. A rule only the unit can check,
// such as a chest inside the blueprint's footprint, does not belong here.
var BuildCases = []Case{
	{"no materials", build + `}`, true},
	{"materials", build + `,"materials":{"x":-20,"y":64,"z":-20}}`, true},
	{"null materials", build + `,"materials":null}`, true},
	{"materials at the area's edge", build + `,"materials":{"x":-500,"y":320,"z":499}}`, true},
	{"materials x outside", build + `,"materials":{"x":500,"y":64,"z":-20}}`, false},
	{"materials y outside", build + `,"materials":{"x":-20,"y":-65,"z":-20}}`, false},
	{"materials z outside", build + `,"materials":{"x":-20,"y":64,"z":-501}}`, false},
	{"materials mistyped", build + `,"materials":"chest"}`, false},
	{"materials extra field", build + `,"materials":{"x":-20,"y":64,"z":-20,"w":1}}`, false},
	{"materials misspelt", build + `,"material":{"x":-20,"y":64,"z":-20}}`, false},
	{"rotation", build + `,"rotation":45}`, false},
	{"no at", `{"template":"build_blueprint","blueprint":"small_house"}`, false},
}
