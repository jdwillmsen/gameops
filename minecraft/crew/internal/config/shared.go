package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

var protectItem = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// sharedChests reads whether the unit takes turns at its chests and leaves
// what other units protect, and how much of each item it protects itself.
func sharedChests(control *url.URL) (bool, map[string]int, error) {
	shared, err := boolDefault("CREW_SHARED_CHESTS", false)
	if err != nil {
		return false, nil, err
	}
	if shared && control == nil {
		return false, nil, errors.New("CREW_SHARED_CHESTS: needs CONTROL_URL, which holds the claims")
	}
	raw := strings.TrimSpace(os.Getenv("CREW_PROTECT"))
	if raw == "" {
		return shared, nil, nil
	}
	if !shared {
		return false, nil, errors.New("CREW_PROTECT: needs CREW_SHARED_CHESTS=true")
	}
	keep := map[string]int{}
	for _, pair := range strings.Split(raw, ",") {
		item, count, ok := strings.Cut(strings.TrimSpace(pair), "=")
		n, err := strconv.Atoi(count)
		if _, twice := keep[item]; !ok || twice || !protectItem.MatchString(item) || err != nil || n < 1 || n > chestclaim.MaxAmount {
			return false, nil, fmt.Errorf("CREW_PROTECT: want item=count pairs like coal=16,bread=8, counts 1 to %d", chestclaim.MaxAmount)
		}
		keep[item] = n
	}
	if len(keep) > chestclaim.MaxItems {
		return false, nil, fmt.Errorf("CREW_PROTECT: at most %d items", chestclaim.MaxItems)
	}
	return shared, keep, nil
}
