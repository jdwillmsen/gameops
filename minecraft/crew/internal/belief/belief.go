// Package belief is what crew knows about itself, built only from packets the
// server sent. It is a belief rather than the truth: a packet the server never
// sends leaves it stale, which is why every snapshot carries UpdatedAt.
package belief

import (
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// gameTypeCreative is the game type UpdatePlayerGameType announces for creative.
const gameTypeCreative = 1

const (
	healthAttribute = "minecraft:health"
	hungerAttribute = "minecraft:player.hunger"
	// Food that has not yet drained into hunger: hunger holds steady while it lasts.
	saturationAttribute = "minecraft:player.saturation"
)

// Snapshot is a copy, safe to hand to another goroutine.
type Snapshot struct {
	Spawned   bool  `json:"spawned"`
	Dead      bool  `json:"dead"`
	Dimension int32 `json:"dimension"`
	// As the server reports it. Bedrock places players at eye height, so this
	// is not the block the unit stands on.
	Position [3]float32 `json:"position"`
	// False until a packet that carries the real position arrives: GameData's
	// Y is a placeholder offset, so the spawn position cannot be trusted.
	PositionKnown bool `json:"position_known"`
	// Degrees, as the server reports them. A /tp to the same position sends no
	// MovePlayer, so a look-only teleport leaves these stale.
	Yaw         float32 `json:"yaw"`
	Pitch       float32 `json:"pitch"`
	Health      float32 `json:"health"`
	HealthKnown bool    `json:"health_known"`
	// Hunger is the food level out of 20.
	Hunger      float32 `json:"hunger"`
	HungerKnown bool    `json:"hunger_known"`
	// Saturation is kept for the unit's own decisions and is not part of the
	// status API.
	Saturation      float32   `json:"-"`
	SaturationKnown bool      `json:"-"`
	UpdatedAt       time.Time `json:"updated_at"`
	// The selected hotbar slot. Unknown until the server moves it or the unit
	// selects one itself: a session starts with no packet that says.
	HeldSlot  int  `json:"held_slot"`
	HeldKnown bool `json:"held_known"`
	// Window 0 only, non-empty slots in slot order.
	// InventoryPending holds until the server has sent the inventory after a
	// spawn, while an empty Inventory says nothing about what is carried.
	InventoryPending bool   `json:"-"`
	Inventory        []Item `json:"inventory"`
	// Effects are what the server has put on the unit and not taken
	// back; the save holds none of them, so an empty list means none.
	Effects []Effect `json:"effects"`
	// UniqueID is the id the world save and the map's live feed know the
	// unit by, as a signed decimal; a string because a 64-bit number does
	// not survive a JavaScript reader. Empty until the session has one.
	UniqueID string `json:"unique_id,omitempty"`
	// Creative says the server put the unit in creative mode. StartGame never
	// says so, so it stays false until the change is announced.
	Creative bool `json:"creative"`
	// Chest is the item worn on the chest, such as elytra; empty when none.
	Chest string `json:"chest,omitempty"`
	// Armour is every worn piece in helmet, chest, legs, boots order, the
	// empty slots left out.
	Armour []ArmourPiece `json:"armour,omitempty"`
	// Offhand is what the other hand holds, nil when nothing.
	Offhand *Item `json:"offhand,omitempty"`
	// Worn is the armour as stacks a request can name, Slot the armour slot.
	Worn []Item `json:"-"`
	// InventoryUnknown says the server has not sent the inventory, so an empty
	// report says nothing about what is carried.
	InventoryUnknown bool `json:"inventory_unknown,omitempty"`
	// GridHeld says a craft left something in a grid, which the inventory does
	// not list and the server destroys if the unit leaves. Nil is unknown. The
	// tracker does not fill it in: the status server asks GridHeld for it.
	GridHeld *bool `json:"grid_held,omitempty"`
	// ContentsSent counts the times the server has sent the whole of the
	// inventory, the armour and the offhand, so that a caller can tell what
	// it was told since a given moment from what it only remembers.
	ContentsSent [3]uint32 `json:"-"`
	// Env is the day phase, biome and rain as the server announced them.
	Env Env `json:"env"`
	// SpawnPoint is where the server says the unit respawns, from a
	// SetSpawnPosition of the player kind. Since 1.16 the server sends the
	// player's position at the time, not the bed's, so a bed and its point
	// are near each other rather than equal.
	SpawnPoint [3]int32 `json:"spawn_point"`
	SpawnKnown bool     `json:"spawn_known"`
	// SpawnSets counts the player spawn points the server has set, so a
	// skill can tell a fresh answer from a point that was already there.
	SpawnSets int `json:"-"`
	// Sleeping is the unit's own sleeping flag, which the server clears at
	// dawn.
	Sleeping bool `json:"sleeping"`
	// Vehicle is the unique ID of what the unit rides as its driver, or 0. It
	// lives here rather than in the actuator because the link can arrive
	// before the position, and so before the actuator exists.
	Vehicle int64 `json:"-"`
}

// Tracker is written by the session's read loop and read by the status API.
type Tracker struct {
	// grid is asked outside mu: what it asks reads this tracker while it holds
	// its own lock.
	grid atomic.Pointer[func() bool]

	mu   sync.RWMutex
	now  func() time.Time
	self uint64
	s    Snapshot

	inv     [inventorySize]stackRef
	armour  [armourSlots]stackRef
	offhand stackRef
	// lastWorn is what each armour slot, and then the offhand, last held. The
	// server empties a slot before it answers the request that moved the piece,
	// and the answer names it by stack ID alone.
	lastWorn  [armourSlots + 1]stackRef
	env       envState
	itemNames map[int32]string
	effects   map[int32]Effect
	uniqueID  string
	// selfUnique is the unique ID links name the unit by; valid with
	// uniqueKnown, since 0 is not reserved.
	selfUnique  int64
	uniqueKnown bool
	spawnedAt   time.Time

	// opened maps stack IDs seen in the open container's window to their
	// stack, data included; nil until a container opens.
	window uint32
	opened map[int32]protocol.ItemStack
}

// inventoryWait bounds how long a spawn's inventory is waited for, so a
// server that never sends one cannot hold the unit's work for good.
const inventoryWait = 5 * time.Second

func New(now func() time.Time) *Tracker { return &Tracker{now: now} }

func (t *Tracker) Spawn(runtimeID uint64, pos mgl32.Vec3, yaw, pitch float32, dimension int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.self = runtimeID
	t.spawnedAt = t.now()
	t.inv = [inventorySize]stackRef{}
	t.armour = [armourSlots]stackRef{}
	t.offhand = stackRef{}
	t.lastWorn = [armourSlots + 1]stackRef{}
	t.env = envState{}
	t.opened = nil
	t.effects = nil
	t.uniqueID = ""
	t.selfUnique, t.uniqueKnown = 0, false
	t.s = Snapshot{Spawned: true, InventoryPending: true, Dimension: dimension, Position: pos, Yaw: yaw, Pitch: pitch, UpdatedAt: t.now()}
}

// SetUniqueID records the id the server gave the unit's player in its game
// data, which is the one its record in the world save is filed under. It
// follows Spawn, which forgets the last session's.
func (t *Tracker) SetUniqueID(id int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.uniqueID = strconv.FormatInt(id, 10)
	t.selfUnique, t.uniqueKnown = id, true
}

func (t *Tracker) Apply(pk packet.Packet) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.s.Spawned {
		return
	}
	switch p := pk.(type) {
	case *packet.MovePlayer:
		if p.EntityRuntimeID != t.self {
			return
		}
		t.s.Position, t.s.PositionKnown = p.Position, true
		t.s.Yaw, t.s.Pitch = p.Yaw, p.Pitch
	case *packet.CorrectPlayerMovePrediction:
		// The server never echoes a client's own walking as MovePlayer; a
		// correction is how it overrules the pose the unit sent. A vehicle
		// correction is about what the unit rides, not where it is.
		if p.PredictionType != packet.PredictionTypePlayer {
			return
		}
		t.s.Position, t.s.PositionKnown = p.Position, true
		t.s.Pitch, t.s.Yaw = p.Rotation.X(), p.Rotation.Y()
	case *packet.UpdateAttributes:
		if p.EntityRuntimeID != t.self {
			return
		}
		for _, a := range p.Attributes {
			switch a.Name {
			case healthAttribute:
				t.s.Health, t.s.HealthKnown = a.Value, true
			case hungerAttribute:
				t.s.Hunger, t.s.HungerKnown = a.Value, true
			case saturationAttribute:
				t.s.Saturation, t.s.SaturationKnown = a.Value, true
			}
		}
	case *packet.Respawn:
		// Only ever about the receiving player, so no runtime ID check; the
		// position is settled only once the server is ready to spawn.
		if p.State != packet.RespawnStateReadyToSpawn {
			return
		}
		t.s.Position, t.s.PositionKnown = p.Position, true
		t.s.Vehicle = 0
	case *packet.SetActorLink:
		if !t.applyLinkLocked(p.EntityLink) {
			return
		}
	case *packet.RemoveActor:
		// A vehicle destroyed under the unit sends no unlink. One it is riding
		// cannot drop out of view, so its removal means the ride is over; a
		// vehicle sent again brings its links with it.
		if p.EntityUniqueID != t.s.Vehicle {
			return
		}
		t.s.Vehicle = 0
	case *packet.AddActor:
		if !t.applyLinksLocked(p.EntityLinks) {
			return
		}
	case *packet.AddPlayer:
		if !t.applyLinksLocked(p.EntityLinks) {
			return
		}
	case *packet.PlayerHotBar:
		if p.WindowID != 0 || !p.SelectHotBarSlot || p.SelectedHotBarSlot >= hotbarSlots {
			return
		}
		t.s.HeldSlot, t.s.HeldKnown = int(p.SelectedHotBarSlot), true
	case *packet.MobEffect:
		t.applyEffectLocked(p)
	case *packet.UpdatePlayerGameType:
		// Broadcast for every player, so only the unit's own id counts.
		if t.uniqueID == "" || strconv.FormatInt(p.PlayerUniqueID, 10) != t.uniqueID {
			return
		}
		t.s.Creative = p.GameType == gameTypeCreative
	case *packet.SetSpawnPosition:
		// The world spawn is not where the unit comes back to.
		if p.SpawnType != packet.SpawnTypePlayer {
			return
		}
		t.s.SpawnPoint, t.s.SpawnKnown = [3]int32{p.Position.X(), p.Position.Y(), p.Position.Z()}, true
		t.s.SpawnSets++
	case *packet.SetActorData:
		if p.EntityRuntimeID != t.self {
			return
		}
		// Flags past the 64th ride in a second word; an update without it
		// leaves the flag as it was.
		flags, ok := p.EntityMetadata[protocol.EntityDataKeyFlagsTwo].(int64)
		if !ok {
			return
		}
		t.s.Sleeping = flags&(1<<(protocol.EntityDataFlagSleeping-64)) != 0
	case *packet.ChangeDimension:
		t.s.Dimension, t.s.Position = p.Dimension, p.Position
		// The old dimension's columns would answer for the new one.
		t.env.biomes = nil
	default:
		if t.applyEnvLocked(pk) {
			// Chunks arrive all the time and say nothing of the unit's own
			// pose, so they do not move UpdatedAt.
			return
		}
		if !t.applyInventoryLocked(pk) {
			return
		}
	}
	t.s.UpdatedAt = t.now()
}

// SetPose records the pose the unit itself sent. The server accepts a walk
// without answering it, so without this the position stays at the last
// teleport or correction.
func (t *Tracker) SetPose(pos mgl32.Vec3, yaw, pitch float32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.s.Spawned {
		return
	}
	t.s.Position, t.s.PositionKnown = pos, true
	t.s.Yaw, t.s.Pitch = yaw, pitch
	t.s.UpdatedAt = t.now()
}

// SetHeld records the hotbar slot the unit itself selected: the server never
// echoes a client's own selection back.
func (t *Tracker) SetHeld(slot int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if slot < 0 || slot >= hotbarSlots {
		return
	}
	t.s.HeldSlot, t.s.HeldKnown = slot, true
	t.s.UpdatedAt = t.now()
}

func (t *Tracker) SetDead(dead bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.s.Dead = dead
	t.s.UpdatedAt = t.now()
}

// Reset is called when a session ends, so a reader never mistakes the last
// session's state for a live one.
func (t *Tracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.self = 0
	t.inv = [inventorySize]stackRef{}
	t.armour = [armourSlots]stackRef{}
	t.offhand = stackRef{}
	t.lastWorn = [armourSlots + 1]stackRef{}
	t.env = envState{}
	t.opened = nil
	t.effects = nil
	t.uniqueID = ""
	t.selfUnique, t.uniqueKnown = 0, false
	t.s = Snapshot{UpdatedAt: t.now()}
}

// applyLinkLocked follows a ride link whose rider is the unit, and says
// whether it was one.
func (t *Tracker) applyLinkLocked(l protocol.EntityLink) bool {
	if !t.uniqueKnown || l.RiderEntityUniqueID != t.selfUnique {
		return false
	}
	switch l.Type {
	case protocol.EntityLinkRider:
		t.s.Vehicle = l.RiddenEntityUniqueID
	case protocol.EntityLinkRemove:
		// Only the ride the unit is on: a late removal of an earlier vehicle
		// must not unseat it from the new one.
		if l.RiddenEntityUniqueID == t.s.Vehicle {
			t.s.Vehicle = 0
		}
	default:
		// A passenger does not steer its vehicle, so it has no rotation to
		// claim and is not riding in the sense the actuator needs.
		t.s.Vehicle = 0
	}
	return true
}

// applyLinksLocked follows the links an actor arrives with, which is how a
// unit already seated when the actor came into view learns of it.
func (t *Tracker) applyLinksLocked(links []protocol.EntityLink) bool {
	found := false
	for _, l := range links {
		if t.applyLinkLocked(l) {
			found = true
		}
	}
	return found
}

// Creative says the unit is in creative mode, without the cost of a snapshot;
// the actuator asks on every tick.
func (t *Tracker) Creative() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.s.Creative
}

// Vehicle is the unique ID of what the unit rides, or 0, without the cost of a
// snapshot; the actuator asks on every tick.
func (t *Tracker) Vehicle() int64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.s.Vehicle
}

func (t *Tracker) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	s := t.s
	s.Inventory = t.inventoryLocked()
	s.Chest = t.chestLocked()
	s.Armour = t.armourLocked()
	s.Offhand = t.offhandLocked()
	s.Worn = t.wornLocked()
	// Unlike InventoryPending this never times out: what the server has not
	// sent cannot be reported as carried or not.
	s.InventoryUnknown = t.s.InventoryPending
	s.Env = t.envLocked()
	s.Effects = t.effectsLocked()
	s.UniqueID = t.uniqueID
	s.InventoryPending = s.InventoryPending && t.now().Sub(t.spawnedAt) < inventoryWait
	return s
}

// SetGrid names what knows whether a crafting grid holds something, for as long
// as a session lasts; nil when there is none.
func (t *Tracker) SetGrid(held func() bool) {
	if held == nil {
		t.grid.Store(nil)
		return
	}
	t.grid.Store(&held)
}

// GridHeld is nil when nothing can say.
func (t *Tracker) GridHeld() *bool {
	f := t.grid.Load()
	if f == nil {
		return nil
	}
	held := (*f)()
	return &held
}
