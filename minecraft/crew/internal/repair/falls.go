package repair

import "strings"

// Falls says the block drops when nothing holds it up. A unit's own chunks
// never show the fall, so one placed over air would be read as standing.
func Falls(name string) bool {
	switch name {
	case "sand", "red_sand", "gravel", "suspicious_sand", "suspicious_gravel", "dragon_egg",
		"anvil", "chipped_anvil", "damaged_anvil":
		return true
	}
	return strings.HasSuffix(name, "_concrete_powder")
}
