package main

import (
	"context"
	"runtime/debug"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/mcproto"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/afk"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/camera"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/control"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/craft"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/squadclient"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/squadmsg"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/statusapi"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// eyeHeight is how far the server places a player's position above the feet.
const eyeHeight = 1.62

type packetWriter interface{ WritePacket(packet.Packet) error }

// unit is one session's read-loop wiring: it fans every packet out to what
// listens to it and owns the actuator, which lives exactly as long as the
// session. Only the read loop calls it.
type unit struct {
	runtimeID uint64
	tracker   *belief.Tracker
	world     *blocks.Store
	hub       *camera.Hub
	runner    *task.Runner
	life      *life.Life
	conn      packetWriter
	items     []protocol.ItemEntry
	// book indexes the recipes the server sends this session.
	book *craft.Book
	// creative is the creative inventory the server sent. It arrives at
	// login, possibly before the actuator exists to read it.
	creative *packet.CreativeContent

	act *act.Actuator
	// chests is nil for a unit that does not share them.
	chests        chestgate.Gate
	correctionLog act.CorrectionLogger
	// afk is the idle reflex, which reads packets the runner never passes
	// it; nil in work mode.
	afk *afk.Reflex
}

func newUnit(runtimeID uint64, tracker *belief.Tracker, world *blocks.Store, hub *camera.Hub, runner *task.Runner, lf *life.Life, conn packetWriter) *unit {
	if lf != nil {
		lf.Spawn(runtimeID)
	}
	return &unit{runtimeID: runtimeID, tracker: tracker, world: world, hub: hub, runner: runner, life: lf, conn: conn, book: craft.NewBook()}
}

// closeCredits dismisses the screen the server shows a unit leaving the End
// by its exit portal. The server ignores the unit's movement until it is
// answered.
func closeCredits(w packetWriter, runtimeID uint64, sc *packet.ShowCredits) error {
	if sc.PlayerRuntimeID != runtimeID || sc.StatusType != packet.ShowCreditsStatusStart {
		return nil
	}
	return w.WritePacket(&packet.ShowCredits{PlayerRuntimeID: runtimeID, StatusType: packet.ShowCreditsStatusEnd})
}

// arrive tells the server the unit has finished loading the dimension it was
// moved to. Until then the server holds it behind a loading screen, as at
// spawn, and drops every action. The Nether is left unfinished on purpose: the
// unit cannot see its blocks, so it must stay unable to act there.
func arrive(w packetWriter, runtimeID uint64, cd *packet.ChangeDimension) error {
	if cd.Dimension == packet.DimensionNether {
		return nil
	}
	done := &packet.PlayerAction{EntityRuntimeID: runtimeID, ActionType: protocol.PlayerActionDimensionChangeDone}
	packets := []packet.Packet{done}
	// The change that brings a unit back from a death elsewhere carries no
	// loading screen ID, and the server ends the session of a client that
	// reports on a loading screen anyway.
	if _, ok := cd.LoadingScreenID.Value(); ok {
		packets = []packet.Packet{
			&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeStart, LoadingScreenID: cd.LoadingScreenID},
			done,
			&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd, LoadingScreenID: cd.LoadingScreenID},
		}
	}
	for _, pk := range packets {
		if err := w.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (u *unit) actuator() *act.Actuator { return u.act }

// apply is the read loop's per-packet fan-out.
func (u *unit) apply(pk packet.Packet) error {
	// The recipe book is stored whatever else the packet reaches, because
	// CraftingData can arrive before the actuator exists to read it.
	if cd, ok := pk.(*packet.CraftingData); ok {
		u.book.Store(cd, u.items)
	}
	if cc, ok := pk.(*packet.CreativeContent); ok {
		u.creative = cc
	}
	u.tracker.Apply(pk)
	if u.life != nil {
		u.life.Apply(pk)
	}
	if u.afk != nil {
		u.afk.Apply(pk)
	}
	// The store is the only requester of sub-chunks, so it sees every
	// packet whether or not the camera is on.
	u.world.Apply(pk, u.conn)
	// After belief: the hub reads the unit's pose back from it.
	if u.hub != nil {
		u.hub.Apply(pk, u.conn)
	}
	if u.act != nil {
		u.act.Apply(pk)
		return nil
	}
	return u.startActing()
}

// heldRecorder tells the tracker (and the camera) what the unit itself did:
// the server echoes back neither its hotbar selection nor its walking.
type heldRecorder struct {
	packetWriter
	runtimeID uint64
	tracker   *belief.Tracker
	hub       *camera.Hub
}

func (h heldRecorder) WritePacket(pk packet.Packet) error {
	err := h.packetWriter.WritePacket(pk)
	if err != nil {
		return err
	}
	switch m := pk.(type) {
	case *packet.MobEquipment:
		if m.EntityRuntimeID == h.runtimeID {
			h.tracker.SetHeld(int(m.HotBarSlot))
			if h.hub != nil {
				h.hub.SetOwnHeld(int(m.HotBarSlot))
			}
		}
	case *packet.PlayerAuthInput:
		h.tracker.SetPose(m.Position, m.Yaw, m.Pitch)
		if h.hub != nil {
			h.hub.PublishSelf()
		}
	}
	return err
}

// sharingActuator is an actuator whose unit shares its chests. It embeds the
// concrete type so that nothing the actuator can do is hidden by the wrapping.
type sharingActuator struct {
	*act.Actuator
	chests chestgate.Gate
}

func (s sharingActuator) ChestGate() chestgate.Gate { return s.chests }

// hands is what the unit's tasks work the world with.
func (u *unit) hands(a *act.Actuator) skill.Actuator {
	if u.chests == nil {
		return a
	}
	return sharingActuator{a, u.chests}
}

// startActing waits for the position the server reports: the spawn game data
// carries only a placeholder, and an actuator started from it would be
// corrected on its first tick.
func (u *unit) startActing() error {
	snap := u.tracker.Snapshot()
	if !snap.PositionKnown {
		return nil
	}
	a := act.New(heldRecorder{packetWriter: u.conn, runtimeID: u.runtimeID, tracker: u.tracker, hub: u.hub}, u.runtimeID, startPose(snap), path.NewSolid(u.world))
	a.SetCorrectionDiagnostics(u.correctionLog, u.world)
	if u.correctionLog != nil {
		a.SetClipDiagnostics(clipReporter{u.correctionLog, clipPosts})
	}
	if u.life != nil {
		a.CountMovement(u.life.MoveCounters())
	}
	a.ItemNames(u.items)
	a.Crafting(u.book, func() []belief.Item { return u.tracker.Snapshot().Inventory })
	a.OnLanded(u.tracker.Placed)
	a.SetCreative(u.tracker.Creative)
	a.SetVehicle(u.tracker.Vehicle)
	if u.creative != nil {
		a.Apply(u.creative)
	}
	// Until the loading screen ends, the server drops every action without an
	// error, so this precedes any task tick.
	if err := a.EndLoadingScreen(); err != nil {
		return err
	}
	u.act = a
	u.tracker.SetGrid(func() bool {
		own, table := a.GridHeld()
		return own || table
	})
	u.runner.SetActuator(u.hands(a))
	return nil
}

func startPose(s belief.Snapshot) act.Pose {
	return act.Pose{
		Feet:     mgl32.Vec3{s.Position[0], s.Position[1] - eyeHeight, s.Position[2]},
		Yaw:      s.Yaw,
		Pitch:    s.Pitch,
		OnGround: true,
	}
}

// died fails the running task: a dead unit has no chest open and no break
// running, and its queue waits for the respawn.
func (u *unit) died() {
	u.runner.Died()
	if u.act != nil {
		u.act.Died()
	}
}

// respawned moves the actuator to where the server put the unit, keeping its
// tick counter so ticks keep rising across the death. The move is a normal
// one: only a teleport the server itself sent may be acknowledged.
func (u *unit) respawned() {
	if u.act == nil {
		return
	}
	s := u.tracker.Snapshot()
	u.act.Apply(&packet.MovePlayer{
		EntityRuntimeID: u.runtimeID,
		Position:        mgl32.Vec3(s.Position),
		Yaw:             s.Yaw,
		Pitch:           s.Pitch,
		OnGround:        true,
	})
}

func (u *unit) end() {
	// The server destroys what a grid holds when a session ends.
	u.tracker.SetGrid(nil)
	u.runner.SessionEnded()
	if u.life != nil {
		u.life.End()
	}
	if u.afk != nil {
		u.afk.End()
	}
}

// newIdleReflex is the idle unit's reflex, or nil in work mode. Life still
// reads every packet in idle mode, so its entity table is the one the seat
// is looked up in.
func newIdleReflex(cfg config.Config, tracker *belief.Tracker, lf *life.Life, log afk.Logger) *afk.Reflex {
	if !cfg.Idle() {
		return nil
	}
	return afk.New(afk.Config{
		Facing: cfg.Facing, HasFacing: cfg.HasFacing,
		Stow: cfg.Stow,
		Seat: cfg.Seat, HasSeat: cfg.HasSeat,
	}, tracker.Snapshot, lf.EachEntity, log)
}

// unitReflex is what the runner falls back on. An idle unit gets the reflex
// that cannot fight in place of life, rather than life with its flags off.
func unitReflex(lf *life.Life, idle *afk.Reflex) task.Reflex {
	if idle != nil {
		return idle
	}
	return lf
}

// workTally hears how the unit's tasks end, which decides whether a unit that
// has drifted out of reach of its work is walked home.
type workTally interface {
	TaskDone()
	TaskOutOfReach()
}

// newUnitRunner is the unit's task runner. The tally is wired here so that no
// runner reaches the unit without it.
func newUnitRunner(newSkills func(task.Template) ([]skill.Skill, error), self func() belief.Snapshot, timeout time.Duration, log skill.Logger, tally workTally) *task.Runner {
	r := task.NewRunner(newSkills, nil, self, timeout, log)
	r.SetOutcome(func(state, reason string) {
		switch {
		case state == task.Done:
			tally.TaskDone()
		case reason == task.ReasonNoReachableTarget:
			tally.TaskOutOfReach()
		}
	})
	return r
}

// lifeConfig maps the settings onto what the unit does on its own. The kit is
// on only when a chest position is configured.
func lifeConfig(cfg config.Config, world skill.ChestWorld) life.Config {
	lc := life.Config{Wander: cfg.IdleWander, Radius: cfg.IdleRadius, Defend: cfg.Defend, Eat: cfg.Eat, Role: warriorRole(cfg.Role), Recover: cfg.RecoverDrops, NightShelter: cfg.NightShelter, World: world}
	lc.Vitals = life.Vitals{RetreatHealth: cfg.RetreatHealth, EmergencyHealth: cfg.EmergencyHealth, RestBelow: cfg.RestBelow, TaskMinHealth: cfg.TaskMinHealth, TaskMinFood: cfg.TaskMinFood}
	if cb := cfg.Combat; cb.Baseline {
		lc.Combat = &life.CombatBaseline{
			FleeHealth: float32(cb.FleeHealth), NightFleeHealth: float32(cb.NightFleeHealth), ResumeHealth: float32(cb.ResumeHealth),
			MinArmour: cb.MinArmour, AvoidNight: cb.AvoidNight, Shield: cb.Shield,
		}
	}
	if h := cfg.Home; h != nil {
		lc.Home = &protocol.BlockPos{h[0], h[1], h[2]}
	}
	if c := cfg.KitChest; c != nil {
		lc.Kit = &life.Kit{Chest: protocol.BlockPos{c[0], c[1], c[2]}, Food: cfg.KitFood, World: world, Reach: float64(cfg.KitReach), Gear: cfg.KitGear}
	}
	if c := cfg.FoodChest; c != nil {
		lc.FoodChest = &protocol.BlockPos{c[0], c[1], c[2]}
	}
	if cfg.InvManage {
		lc.Inventory = &life.Inventory{
			Policy: inventory.Policy{FullSlots: cfg.InvFullSlots, KeepFood: cfg.InvKeepFood, KeepBlocks: cfg.InvKeepBlocks, KeepFiller: cfg.InvKeepFiller, SpareTools: cfg.InvSpareTools},
			World:  world,
			Reach:  float64(cfg.InvReach),
		}
		if c := cfg.InvChest; c != nil {
			pos := protocol.BlockPos{c[0], c[1], c[2]}
			lc.Inventory.Chest = &pos
		}
	}
	return lc
}

// The warrior engine and the squad client meet in squadmsg's types, so the
// client is the engine's chain of command with no adapter between them. The
// engine finds the roster by asserting it on the Squad it was handed, so the
// one client must be both; a wrapper around it would silently switch the
// boss tactics' roster off.
var (
	_ life.Squad  = (*squadclient.Client)(nil)
	_ life.Roster = (*squadclient.Client)(nil)
)

// warriorRole is the role the life engine fights as. A builder role gives
// it nothing, so the unit keeps the reactive defence.
// unitInfo is who the status API says this process is. The role goes out for
// every role, builder ones included, because the status API is the one path
// crew-control already reads from each unit.
func unitInfo(cfg config.Config) statusapi.Unit {
	return statusapi.Unit{ID: cfg.UnitID, Name: cfg.Username, Role: string(cfg.Role)}
}

const advertiseTimeout = 2 * time.Second

// identityOf is what the unit claims to be in its hello.
func identityOf(cfg config.Config) control.Identity {
	// A warrior fights with what the chest arms it with, and a unit told to
	// take its gear from the chest has no tools without it.
	return control.Identity{Name: cfg.Username, Role: cfg.SkinRole, Squad: cfg.Squad, World: cfg.World,
		NeedsKit: cfg.Role.IsWarrior() || cfg.KitGear}
}

// factsOf is what the hello says of this build and the server it joined.
func factsOf(cfg config.Config, serverVersion string, protocolID int32, uniqueID int64) control.Facts {
	// What this build can do; the controller cuts it to what the role allows.
	caps := []string{"mine", "fell", "haul", "shaft", "deposit", "fight", "repair", "build", "drain"}
	if cfg.CameraEnabled {
		caps = append(caps, "camera")
	}
	// Without it the controller drops the claims this unit made before.
	if cfg.SharedChests {
		caps = append(caps, chestclaim.Capability)
	}
	return control.Facts{CrewVersion: version, Build: buildRevision(), KitRev: cfg.KitRev,
		ServerVersion: serverVersion, Protocol: protocolID, UniqueID: uniqueID, Capabilities: caps}
}

// serverVersion is the version the server advertises, empty when it does not
// answer. The game data's own field is not one: a server may send "*".
func serverVersion(ctx context.Context, addr string) string {
	ctx, cancel := context.WithTimeout(ctx, advertiseTimeout)
	defer cancel()
	ad, err := mcproto.Advertise(ctx, addr)
	if err != nil {
		return ""
	}
	return ad.Version
}

// buildRevision is the commit the binary was built from, empty when the build
// did not record it.
func buildRevision() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

func warriorRole(r config.Role) string {
	if r.IsWarrior() {
		return string(r)
	}
	return ""
}

// newSquadClient builds the warrior's seat in its squad over the same
// crew-control base URL and work token the task client uses. It returns nil
// for an idle unit, a unit with no warrior role, or a warrior with no crew-control to
// reach — that one still fights, but leads itself and hears no orders.
func newSquadClient(cfg config.Config, snapshot func() belief.Snapshot, log squadclient.Logger) *squadclient.Client {
	if cfg.Idle() || !cfg.Role.IsWarrior() || cfg.ControlURL == nil {
		return nil
	}
	c := squadclient.New(cfg.ControlURL, cfg.UnitID, cfg.Squad, "", squadmsg.Role(cfg.Role), cfg.ControlToken, log)
	c.SetSource(func() squadmsg.Status { return squadStatus(snapshot()) })
	return c
}

// squadStatus reports how the unit is, straight from belief, on the wire the
// squad routes read. The position is the feet — the leader anchor and the
// console's "where it stands" both mean the ground, while belief carries the
// eye position the server reports. Health unknown is not a dead heart: the
// store reads a reported zero as dead, so until the server says a number
// the wire carries a full one, which nothing reads as lost.
func squadStatus(s belief.Snapshot) squadmsg.Status {
	weapon := ""
	if s.HeldKnown {
		for _, it := range s.Inventory {
			if it.Slot == s.HeldSlot && it.Count > 0 {
				weapon = it.Name
				break
			}
		}
	}
	hp := 20.0
	if s.HealthKnown {
		hp = float64(s.Health)
	}
	return squadmsg.Status{
		HP:     hp,
		Food:   int(s.Hunger),
		Weapon: weapon,
		Pos:    squadmsg.Pos{X: s.Position[0], Y: s.Position[1] - eyeHeight, Z: s.Position[2]},
	}
}

// unitSkillOptions gives the options each of a unit's tasks builds its skills
// with. What must outlast a task is made here, once.
func unitSkillOptions(cfg config.Config, log skill.Logger, guard skill.Guard, journal *scaffold.Journal) func() []skill.Option {
	upkeep, traps := skill.NewUpkeepMemory(), skill.NewTrapMemory()
	return func() []skill.Option {
		opts := []skill.Option{skill.WithLogger(log), skill.WithGuard(guard), skill.WithTrapMemory(traps),
			skill.WithPolicy(inventory.Policy{KeepBlocks: cfg.InvKeepBlocks, KeepFiller: cfg.InvKeepFiller})}
		if journal != nil {
			opts = append(opts, skill.WithScaffold(journal))
		}
		if cfg.ToolUpkeep {
			opts = append(opts, skill.WithToolUpkeep(), skill.WithUpkeepMemory(upkeep))
		}
		if h := cfg.Home; h != nil {
			opts = append(opts, skill.WithHome(protocol.BlockPos{h[0], h[1], h[2]}))
		}
		return opts
	}
}
