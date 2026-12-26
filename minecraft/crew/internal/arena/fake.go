package arena

import "strings"

// FakeConsole records commands and answers with a scripted response, so the
// director and its command builders can run without a server.
type FakeConsole struct {
	Cmds    []string
	Respond func(cmd string) (string, error)
}

func (f *FakeConsole) Exec(cmd string) (string, error) {
	f.Cmds = append(f.Cmds, cmd)
	var out string
	var err error
	if f.Respond != nil {
		out, err = f.Respond(cmd)
	}
	// Unless a script says otherwise the scoreboard is empty: every mob that
	// went out of sight died.
	if out == "" && err == nil && strings.HasPrefix(cmd, "scoreboard players test ") {
		out = "There are no tracked players on the scoreboard"
	}
	// Likewise nothing has changed type.
	if out == "" && err == nil && (strings.HasPrefix(cmd, "testfor @e[type=zoglin") || strings.HasPrefix(cmd, "testfor @e[type=zombie_pigman")) {
		out = "No targets matched selector"
	}
	return out, err
}

// Count returns how many recorded commands contain sub, for assertions.
func (f *FakeConsole) Count(sub string) int {
	n := 0
	for _, cmd := range f.Cmds {
		if strings.Contains(cmd, sub) {
			n++
		}
	}
	return n
}
