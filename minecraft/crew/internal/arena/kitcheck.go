package arena

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrKitMissing is a run refused because a warrior did not have its kit.
var ErrKitMissing = errors.New("a warrior is without its kit")

const kitCheckTries = 3

// kitPackHold is how many of the unit-kit pack's 2 s steps it is told to leave
// a warrior alone while its inventory is emptied and refilled.
const kitPackHold = 30

// kitHoldRenew renews a hold halfway through its countdown.
const kitHoldRenew = kitPackHold * time.Second

type kitPiece struct{ item, slot string }

// enchantmentsNote goes out with every kitted run: the check reads item types
// only.
const enchantmentsNote = "enchantments not checked"

// validateKitting refuses what kitting would damage or could not keep, before
// anything is cleared. Kitting empties an inventory, so only the squad's own
// warriors may be named, whoever --crew-names lets stay online. Under a kit
// below tier 5 the lab's unit-kit pack sees no netherite chestplate and adds
// its own partway through the run.
func (d *Director) validateKitting() error {
	if err := ValidateWarriorKits(d.Warriors, d.WarriorKits); err != nil {
		return err
	}
	for i, kit := range d.WarriorKits {
		if !slices.Contains(DefaultDuelists, d.Warriors[i]) {
			return fmt.Errorf("arena: kitting clears an inventory and %q is not one of the arena's warriors (%s)", d.Warriors[i], strings.Join(DefaultDuelists, ", "))
		}
		if role, _, _ := strings.Cut(kit, "/"); role != "vanguard" && role != "duelist" && role != "ranger" {
			return fmt.Errorf("arena: warrior kit %q is not a squad role's (vanguard, duelist, ranger)", kit)
		}
		if !strings.HasSuffix(kit, "/t5") && !strings.HasSuffix(kit, "/t6") {
			return fmt.Errorf("arena: warrior kit %q is below t5; the lab's unit-kit pack would replace it mid-run", kit)
		}
	}
	return nil
}

// emptyWarriors clears every warrior about to be kitted, so old pieces neither
// pile up nor pass for the new kit. It is also what vouches for enchantments:
// no command reads them, but everything then held came from the kit's file.
func (d *Director) emptyWarriors() error {
	for i := range d.WarriorKits {
		name := d.Warriors[i]
		// The pack would otherwise see the empty inventory and hand out a
		// second kit. Without the pack there is no objective and no harm.
		if err := d.holdKitPack(name, kitPackHold); err != nil {
			return err
		}
		if _, err := d.exec(fmt.Sprintf("clear %q", name)); err != nil {
			return err
		}
	}
	return nil
}

func (d *Director) holdKitPack(name string, steps int) error {
	_, err := d.exec(kitPackHoldCommand(name, steps))
	return err
}

func kitPackHoldCommand(name string, steps int) string {
	return fmt.Sprintf("scoreboard players set @a[name=%q] kitwait %d", name, steps)
}

// releaseKitPack lets the pack look after the warriors again at once.
func (d *Director) releaseKitPack() {
	for i := range d.WarriorKits {
		if err := d.holdKitPack(d.Warriors[i], 0); err != nil {
			d.logf("arena: could not release the kit pack for %s, it resumes within %ds: %v", d.Warriors[i], 2*kitPackHold, err)
		}
	}
}

// kitPieces is what a tier 5 or 6 catalog kit leaves on a player.
func kitPieces(kit string) []kitPiece {
	role, _, _ := strings.Cut(kit, "/")
	pieces := []kitPiece{
		{"netherite_helmet", "slot.armor.head"},
		{"netherite_chestplate", "slot.armor.chest"},
		{"netherite_leggings", "slot.armor.legs"},
		{"netherite_boots", "slot.armor.feet"},
		{"netherite_sword", ""},
		{"golden_apple", ""},
		{"totem_of_undying", ""},
	}
	switch role {
	case "vanguard":
		pieces = append(pieces, kitPiece{"shield", ""})
	case "ranger":
		pieces = append(pieces, kitPiece{"bow", ""}, kitPiece{"arrow", ""})
	}
	return pieces
}

func hasItemCommand(name string, p kitPiece) string {
	item := "item=" + p.item
	if p.slot != "" {
		item += ",location=" + p.slot
	}
	return fmt.Sprintf("testfor @a[name=%q,hasitem={%s}]", name, item)
}

// missingPieces lists what of its kit a warrior does not have. A kit is
// dropped at its feet and put on a moment later, so a miss is asked again.
func (d *Director) missingPieces(name, kit string) ([]string, error) {
	var missing []string
	for try := 0; try < kitCheckTries; try++ {
		if try > 0 {
			d.sleep(2 * time.Second)
		}
		missing = missing[:0]
		for _, p := range kitPieces(kit) {
			n, err := d.countCmd(hasItemCommand(name, p), "kit of "+name)
			if err != nil {
				return nil, err
			}
			if n == 0 {
				missing = append(missing, p.item)
			}
		}
		if len(missing) == 0 {
			break
		}
	}
	return missing, nil
}

func (d *Director) verifyKits() error {
	for i, kit := range d.WarriorKits {
		name := d.Warriors[i]
		missing, err := d.missingPieces(name, kit)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return fmt.Errorf("arena: %w: %s has no %s from %s", ErrKitMissing, name, strings.Join(missing, ", "), kit)
		}
	}
	d.logf("arena: every kit piece is in place; %s", enchantmentsNote)
	return nil
}

// restoreKits runs after kitting failed part way, so that no warrior is left
// with an emptied inventory.
func (d *Director) restoreKits(cause error) {
	d.logf("arena: KITTING FAILED after inventories were cleared: %v", cause)
	for i, kit := range d.WarriorKits {
		name := d.Warriors[i]
		if missing, err := d.missingPieces(name, kit); err == nil && len(missing) == 0 {
			continue
		}
		d.logf("arena: giving %s the whole of %s again", name, kit)
		err := d.giveKit(name, kit)
		if err == nil {
			d.sleep(warriorKitGap)
			var missing []string
			if missing, err = d.missingPieces(name, kit); err == nil && len(missing) > 0 {
				err = fmt.Errorf("no %s", strings.Join(missing, ", "))
			}
		}
		if err != nil {
			d.logf("arena: WARNING: %s IS STILL WITHOUT ITS KIT, check it by hand: %v", name, err)
		}
	}
}
