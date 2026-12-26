// Package act turns skill intent into the packets the server accepts as
// actions, and keeps the unit's predicted pose in step with what it sent. It
// is the only writer of action packets.
package act

import (
	"math"
	"strings"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/craft"
)

// metricCorrections counts the times the server overruled the predicted pose.
// A model that matches the server's keeps it near zero; a rise after a
// movement change means the prediction has drifted from the server's.
var metricCorrections = promauto.NewCounter(prometheus.CounterOpts{
	Name: "crew_movement_corrections_total",
	Help: "Server corrections of the unit's predicted movement.",
})

// metricTravel counts ground covered by the unit's own inputs, so a teleport or
// a ride adds nothing.
var metricTravel = promauto.NewCounter(prometheus.CounterOpts{
	Name: "crew_travel_blocks_total",
	Help: "Horizontal distance the unit moved itself, in blocks.",
})

// firstTick is arbitrary: the server only needs ticks to rise.
const firstTick = 100

// sentHistory covers a correction's round trip: the server names the corrected
// tick, and by then later inputs have already been sent. Corrections in the
// wild name inputs several seconds old — repeats of ones already adopted, and
// answers delayed past a lag spike — so the window outlives the nominal round
// trip by a wide margin; a lost input is measured against the newest pose,
// which makes the correction read as a no-op.
const sentHistory = 256

// sentTick is what one PlayerAuthInput claimed, kept so a correction is
// compared with the tick it names rather than the newest one.
type sentTick struct {
	tick   uint64
	pose   Pose
	stepUp bool
	skill  string
}

// PacketWriter is the connection's write half.
type PacketWriter interface{ WritePacket(packet.Packet) error }

// Input is one tick of intent.
type Input struct {
	// Forward is the walk input in [0, 1] along Yaw.
	Forward    float32
	Yaw, Pitch float32
	Jump       bool
	// Sprint asks to sprint while moving forward. The model ends it on a
	// collision, in water and when Forward is not positive, and the packets
	// follow; the caller stops asking when the unit is too hungry to sprint,
	// which the model cannot see.
	Sprint bool
	// Break rides this tick's input as a block action.
	Break *BreakAction
	// StartUsing marks this tick as the one where the unit begins using the
	// held item, as eating does. Send it once, after UseItem.
	StartUsing bool
	// Sneak holds the sneak key down for this tick.
	Sneak bool
	// Glide asks for an elytra glide: held in the air it starts one, held
	// while gliding it carries on, and dropped it ends it. Forward and Jump
	// are ignored while it flies, and the look steers. The caller must have
	// the elytra on; the model cannot see it.
	Glide bool
}

// Actuator is safe to call from a skill goroutine while Apply runs on the
// read loop.
type Actuator struct {
	mu                    sync.Mutex
	w                     PacketWriter
	runtimeID             uint64
	solid                 Solid
	pose                  Pose
	tick                  uint64
	lastStepUp            bool
	skill                 string
	leap                  Leap
	correctionLogger      CorrectionLogger
	blockNames            BlockNames
	lastCorrectionLog     time.Time
	suppressedCorrections uint64
	moves                 *MoveCounters
	clipLogger            CorrectionLogger
	clipLogged            map[string]time.Time
	clipSuppressed        map[string]uint64
	// insideBlock is set while the predicted body sits inside a block, so a
	// stay is one event and not one per tick.
	insideBlock bool
	// sneaking is what the last input told the server, so a change goes out
	// as a start or a stop and not as a held key every tick.
	sneaking bool
	// ackTeleport is set when the server teleports the unit. The server
	// ignores the unit's input, rotation included, until an input says the
	// teleport was handled. Tick reads it with the pose under one lock, so an
	// acknowledgement never goes out with a pose older than the teleport.
	ackTeleport bool
	now         func() time.Time
	sent        [sentHistory]sentTick

	itemIDs map[string]int32
	// inv is the unit's own window-0 inventory, kept from the server's slot
	// updates so a placement can find the item to hold.
	inv [inventorySlots]protocol.ItemInstance
	// move holds the request ID carrying an item to the hotbar, whose answer
	// the placement waits for; 0 means none is in flight.
	move int32
	// moveRefused says the last answered move was refused and is being asked
	// once more.
	moveRefused bool
	// moveTick is the tick the move was sent on, so a move the server never
	// answers can be told from one whose answer is merely late.
	moveTick uint64
	// abandoned holds the requests whose answer nobody waits for: a move
	// that was given up on, and the give-back of a refused craft.
	abandoned map[int32]bool
	// reqItem notes, per request still unanswered, the item it moved in
	// window 0: answers name counts and stack IDs but never items.
	reqItem     map[int32]int32
	landed      func(slot int, item int32, count int, stackID int32)
	cont        container
	nextRequest int32
	responses   map[int32]uint8

	book   *craft.Book
	invOf  func() []belief.Item
	crafts craftState

	// creative reads whether the unit is in creative mode; nil means never.
	creative func() bool
	// vehicle reads what the unit rides, from belief; nil means never.
	vehicle func() int64
	// riding is the vehicle the last input was sent for, so a mount or a
	// dismount is seen on the tick it happens.
	riding int64
	// creativeIDs maps an item's runtime ID to the ID a creative-inventory
	// request must quote, which is a different number.
	creativeIDs map[int32]uint32
	// takenStack is, per hotbar slot, the stack ID of the stack a creative
	// take put there, and zero for a slot it did not fill. It only counts
	// while the slot still holds that stack: the server keeps a stack's ID
	// through placements and inventory refreshes and gives a new one on any
	// change of the stack.
	takenStack [hotbarSlots]int32
	// slotUse is, per hotbar slot, when the unit last took or held its item,
	// on a counter that only ever rises; the least recent is replaced first.
	slotUse  [hotbarSlots]uint64
	useClock uint64
	// replacing maps a creative request that destroys a hotbar stack to that
	// slot: the answer names no items, so the slot must be cleared before the
	// answer fills it with the new one.
	replacing map[int32]int
	// takes holds the creative takes awaiting an answer, so the answer, even
	// a late one nobody waits for, records the slot as the unit's own.
	takes map[int32]creativeTake
}

// creativeTake is a creative take in flight.
type creativeTake struct {
	slot int
	item int32
	at   time.Time
}

type CorrectionLogger interface {
	Info(event string, fields map[string]any)
}

type BlockNames interface {
	Block(protocol.BlockPos) (string, bool)
}

// New starts the unit at pose. Collision queries go to solid.
func New(w PacketWriter, runtimeID uint64, start Pose, solid Solid) *Actuator {
	return &Actuator{
		w: w, runtimeID: runtimeID, solid: solid, pose: start,
		tick: firstTick, nextRequest: -3, reqItem: map[int32]int32{},
		responses: map[int32]uint8{}, abandoned: map[int32]bool{}, replacing: map[int32]int{}, takes: map[int32]creativeTake{},
		now: time.Now, crafts: newCraftState(),
	}
}

// EndLoadingScreen must be sent once per session, after spawn and the chunk
// radius request and before the first Tick. Until then the server holds the
// unit under a loading-screen ability layer and drops every action without
// an error.
func (a *Actuator) EndLoadingScreen() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.w.WritePacket(&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd})
}

// Pose is the predicted pose.
func (a *Actuator) Pose() Pose {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pose
}

// Ticks counts the inputs sent so far, so the runner can tell whether a step
// already sent its input.
func (a *Actuator) Ticks() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tick - firstTick
}

func (a *Actuator) SetCorrectionDiagnostics(log CorrectionLogger, blocks BlockNames) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.correctionLogger, a.blockNames = log, blocks
}

func (a *Actuator) SetSkill(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.skill = name
}

// Tick sends exactly one PlayerAuthInput and advances the pose by it. Call it
// every 50 ms while the unit is spawned, with or without a skill; an idle tick
// still has to be sent so the server sees the unit's leftover momentum.
func (a *Actuator) Tick(in Input) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p := a.pose
	p.Yaw, p.Pitch = in.Yaw, in.Pitch
	vehicle := a.vehicleLocked()
	if vehicle != a.riding {
		// Whatever the unit was carrying belongs to the walk it left or the
		// ride it left; neither goes on into the next one.
		p.Carry, p.vy, p.launched, p.thrown, p.climbed = mgl32.Vec2{}, 0, false, false, false
	}
	var next Pose
	var step stepInfo
	if vehicle != 0 {
		// The vehicle carries the unit, so the walking model would only claim
		// a fall the server corrects every tick. The unit stays where the
		// server last put it.
		next = p
		next.sprinting, next.gliding = false, false
	} else if in.Glide && (p.gliding || !p.OnGround) && WaterDepth(a.solid, p.Feet) == 0 {
		next, step = p.glide(a.solid)
	} else {
		if p.gliding {
			p = p.endGlide()
		}
		next, step = p.advance(in.Forward, in.Jump, in.Sprint, a.solid)
		// The planner routes round the End's ways out, but a unit steered
		// straight at a foe or a player does not ask the planner.
		if a.exits(next.Feet) && !a.exits(p.Feet) {
			in.Forward, in.Jump, in.Sprint = 0, false, false
			p.Carry = mgl32.Vec2{}
			next, step = p.advance(0, false, false, a.solid)
		}
	}
	wasGliding := a.pose.gliding

	flags := protocol.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagBlockBreakingDelayEnabled)
	switch {
	case in.Forward > 0:
		flags.Set(packet.InputFlagUp)
	case in.Forward < 0:
		flags.Set(packet.InputFlagDown)
	}
	if in.Sprint && in.Forward > 0 {
		flags.Set(packet.InputFlagSprintDown)
	}
	switch {
	case next.sprinting:
		flags.Set(packet.InputFlagSprinting)
		if !p.sprinting {
			flags.Set(packet.InputFlagStartSprinting)
		}
	case p.sprinting:
		flags.Set(packet.InputFlagStopSprinting)
	}
	if step.takeoff {
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagStartJumping)
		flags.Set(packet.InputFlagJumpDown)
	}
	if step.climbUp {
		flags.Set(packet.InputFlagJumping)
		if step.grounded {
			flags.Set(packet.InputFlagStartJumping)
			flags.Set(packet.InputFlagJumpDown)
		}
	}
	if step.airborne {
		flags.Set(packet.InputFlagJumping)
	}
	if step.swimUp {
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagJumpDown)
		flags.Set(packet.InputFlagWantUp)
	}
	if next.gliding && next.glideAge <= glideStartTicks {
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagJumpDown)
		flags.Set(packet.InputFlagStartJumping)
		flags.Set(packet.InputFlagStartGliding)
	}
	if wasGliding && !next.gliding {
		flags.Set(packet.InputFlagStopGliding)
	}
	if vehicle != 0 {
		flags.Set(packet.InputFlagClientPredictedVehicle)
	} else if next.OnGround {
		flags.Set(packet.InputFlagVerticalCollision)
	}
	if a.ackTeleport {
		flags.Set(packet.InputFlagHandledTeleport)
	}

	pk := &packet.PlayerAuthInput{
		Pitch:              in.Pitch,
		Yaw:                in.Yaw,
		Position:           next.Feet.Add(mgl32.Vec3{0, eyeHeight, 0}),
		MoveVector:         mgl32.Vec2{0, in.Forward},
		HeadYaw:            in.Yaw,
		InputData:          flags,
		InputMode:          packet.InputModeMouse,
		PlayMode:           packet.PlayModeNormal,
		InteractionModel:   packet.InteractionModelClassic,
		InteractPitch:      in.Pitch,
		InteractYaw:        in.Yaw,
		Tick:               a.tick,
		Delta:              step.delta,
		AnalogueMoveVector: mgl32.Vec2{0, in.Forward},
		RawMoveVector:      mgl32.Vec2{0, in.Forward},
	}
	if vehicle != 0 {
		// A rider's own yaw is overridden by its vehicle's, so the vehicle
		// rotation is how a seated unit faces anything.
		pk.ClientPredictedVehicle = protocol.Option(vehicle)
		pk.VehicleRotation = protocol.Option(mgl32.Vec2{in.Pitch, in.Yaw})
	}
	if in.StartUsing {
		pk.InputData.Set(packet.InputFlagStartUsingItem)
	}
	if in.Sneak {
		pk.InputData.Set(packet.InputFlagSneaking)
		pk.InputData.Set(packet.InputFlagSneakDown)
	}
	switch {
	case in.Sneak && !a.sneaking:
		pk.InputData.Set(packet.InputFlagStartSneaking)
	case !in.Sneak && a.sneaking:
		pk.InputData.Set(packet.InputFlagStopSneaking)
	}
	if in.Break != nil && !a.skipsBreak(in.Break) {
		pk.InputData.Set(packet.InputFlagPerformBlockActions)
		pk.BlockActions = protocol.Option([]protocol.PlayerBlockAction{in.Break.action()})
	}
	if err := a.w.WritePacket(pk); err != nil {
		return err
	}
	metricTravel.Add(math.Hypot(float64(next.Feet.X()-a.pose.Feet.X()), float64(next.Feet.Z()-a.pose.Feet.Z())))
	a.pose = next
	if a.leap.Under && next.OnGround {
		// a.tick has not moved on yet, so this is the count after this input.
		a.leap.landed(next.Feet, a.tick-firstTick+1)
	}
	a.ackTeleport = false
	a.riding = vehicle
	if next.sprinting && a.moves != nil {
		a.moves.sprint.Add(1)
	}
	a.sneaking = in.Sneak
	a.lastStepUp = step.stepUp
	record := sentTick{tick: a.tick, pose: next, stepUp: step.stepUp, skill: a.skill}
	a.sent[a.tick%sentHistory] = record
	a.tick++
	depth := overlapDepth(a.solid, next.Feet)
	if inside := depth > clipDepth; inside && !a.insideBlock {
		a.noteClip(ClipPredictedInside, depth, record)
	}
	a.insideBlock = depth > clipDepth
	return nil
}

// exits reports whether a body with its feet here reaches into a block that
// takes the unit out of the End. It needs the block names to know.
func (a *Actuator) exits(feet mgl32.Vec3) bool {
	if a.blockNames == nil {
		return false
	}
	lo := func(v float32) int32 { return int32(math.Floor(float64(v))) }
	for x := lo(feet.X() - halfWidth); x <= lo(feet.X()+halfWidth); x++ {
		for y := lo(feet.Y()); y <= lo(feet.Y()+bodyHeight); y++ {
			for z := lo(feet.Z() - halfWidth); z <= lo(feet.Z()+halfWidth); z++ {
				switch name, _ := a.blockNames.Block(protocol.BlockPos{x, y, z}); name {
				case "end_portal", "end_gateway":
					return true
				}
			}
		}
	}
	return false
}

// skipsBreak says a creative unit must not send the follow-ups of a break:
// the block goes the moment the break starts, so there is nothing left to
// continue or abort.
func (a *Actuator) skipsBreak(b *BreakAction) bool {
	return b.Phase != BreakStart && a.creative != nil && a.creative()
}

// Apply feeds server packets in. It adopts the server's position when it
// corrects or teleports the unit, takes the server's knockback as velocity,
// and tracks the container and item-request replies Deposit depends on.
func (a *Actuator) Apply(pk packet.Packet) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch p := pk.(type) {
	case *packet.CorrectPlayerMovePrediction:
		// A vehicle correction carries the vehicle's position and rotation,
		// not the unit's feet.
		if p.PredictionType != packet.PredictionTypePlayer {
			return
		}
		metricCorrections.Inc()
		if a.moves != nil {
			a.moves.corrections.Add(1)
		}
		a.logCorrection(p)
		a.noteCorrectionClip(p)
		a.lastStepUp = false
		feet := p.Position.Sub(mgl32.Vec3{0, eyeHeight, 0})
		// A correction repeating the position the unit already sent moves
		// nothing: the server is correcting the ground flag or the facing.
		// Rebuilding the pose on one throws away the velocity the unit is
		// mid-way through — restarting every jump and dragging every walk
		// — and the short input that follows earns another correction.
		// Only one that really moves the unit rewrites the motion.
		sent, known := a.sentInput(p.Tick)
		if known && sent.pose.Feet == feet || !known && a.pose.Feet == feet {
			a.pose.Yaw, a.pose.Pitch, a.pose.OnGround = p.Rotation.Y(), p.Rotation.X(), p.OnGround
			break
		}
		a.pose = Pose{
			Feet:     feet,
			Pitch:    p.Rotation.X(),
			Yaw:      p.Rotation.Y(),
			OnGround: p.OnGround,
			// The delta is the velocity of the next step, drag and gravity
			// already applied, so it is taken as is on every axis.
			Carry: mgl32.Vec2{p.Delta.X(), p.Delta.Z()},
			// The server was told about the sprint and has not changed its
			// mind; forgetting it would leave a stop unsent.
			sprinting:  a.pose.sprinting,
			inWater:    a.pose.inWater,
			climbed:    a.pose.climbed,
			sprintHalt: a.pose.sprintHalt,
			// The glide goes on through a correction, on the velocity the
			// server says it has.
			gliding:  a.pose.gliding,
			glideAge: a.pose.glideAge,
			boost:    a.pose.boost,
			glideV:   p.Delta,
		}
		if !a.pose.gliding && !p.OnGround {
			a.pose.vy = p.Delta.Y()
		}
	case *packet.SetActorMotion:
		if p.EntityRuntimeID == a.runtimeID {
			a.pose.knock(p.Velocity)
		}
	case *packet.MovePlayer:
		if p.EntityRuntimeID != a.runtimeID {
			return
		}
		// A server-side move is a teleport or a respawn, and the server's
		// sprint ends with it; keeping ours would hold back the start that
		// a still-held sprint needs.
		a.pose = Pose{
			Feet:     p.Position.Sub(mgl32.Vec3{0, eyeHeight, 0}),
			Pitch:    p.Pitch,
			Yaw:      p.Yaw,
			OnGround: p.OnGround,
		}
		if p.Mode == packet.MoveModeTeleport {
			a.ackTeleport = true
		}
		a.leap.drop()
	case *packet.Respawn:
		a.pose.sprinting, a.pose.sprintHalt, a.pose.climbed = false, false, false
		a.pose.gliding, a.pose.boost = false, 0
	case *packet.ChangeDimension:
		a.pose.sprinting, a.pose.sprintHalt = false, false
		a.pose.gliding, a.pose.boost = false, 0
		if p.Dimension == packet.DimensionNether {
			return
		}
		// The server sends no move of its own for a dimension change, and the
		// old pose names a place in the dimension just left.
		a.pose = Pose{
			Feet:  p.Position.Sub(mgl32.Vec3{0, eyeHeight, 0}),
			Pitch: a.pose.Pitch,
			Yaw:   a.pose.Yaw,
		}
		a.leap.drop()
	default:
		a.applyContainerLocked(pk)
	}
}

// sentInput returns the record of the tick a correction names, and whether
// that record really belongs to that tick.
func (a *Actuator) sentInput(tick uint64) (sentTick, bool) {
	sent := a.sent[tick%sentHistory]
	return sent, sent.tick == tick && tick >= firstTick
}

// noteCorrectionClip tells a correction of a tick that ran through a block
// from one of a tick in free space.
func (a *Actuator) noteCorrectionClip(p *packet.CorrectPlayerMovePrediction) {
	sent, found := a.sentInput(p.Tick)
	if !found {
		sent = sentTick{pose: a.pose, skill: a.skill}
	}
	if depth := overlapDepth(a.solid, sent.pose.Feet); depth > clipDepth {
		a.noteClip(ClipCorrectedInside, depth, sent)
		return
	}
	a.noteClip(ClipCorrectedClear, 0, sent)
}

func (a *Actuator) logCorrection(p *packet.CorrectPlayerMovePrediction) {
	if a.correctionLogger == nil {
		return
	}
	now := a.now()
	if !a.lastCorrectionLog.IsZero() && now.Sub(a.lastCorrectionLog) < 10*time.Second {
		a.suppressedCorrections++
		return
	}
	sent, found := a.sentInput(p.Tick)
	if !found {
		sent, found = sentTick{pose: a.pose, stepUp: a.lastStepUp, skill: a.skill}, false
	}
	predicted := sent.pose.Feet
	corrected := p.Position.Sub(mgl32.Vec3{0, eyeHeight, 0})
	delta := corrected.Sub(predicted)
	axis, component := "x", delta[0]
	for i, name := range []string{"y", "z"} {
		if math.Abs(float64(delta[i+1])) > math.Abs(float64(component)) {
			axis, component = name, delta[i+1]
		}
	}
	sign := "+"
	if component < 0 {
		sign = "-"
	}
	feet := blockPos(predicted)
	below := protocol.BlockPos{feet[0], int32(math.Floor(float64(predicted[1]) - 0.01)), feet[2]}
	dir := forwardDir(sent.pose.Yaw)
	ahead := blockPos(mgl32.Vec3{predicted[0] + dir[0], predicted[1], predicted[2] + dir[1]})
	fields := map[string]any{
		"skill": skillOrIdle(sent.skill), "on_ground": sent.pose.OnGround,
		"step": sent.stepUp, "vy": round2(sent.pose.vy), "tick_found": found,
		"dist": round2(float32(math.Sqrt(float64(delta.Dot(delta))))),
		"axis": axis, "axis_sign": sign,
		"below": a.blockName(below), "feet": a.blockName(feet), "ahead": a.blockName(ahead),
		"suppressed": a.suppressedCorrections,
	}
	a.correctionLogger.Info("movement_corrected", fields)
	a.lastCorrectionLog = now
	a.suppressedCorrections = 0
}

func (a *Actuator) blockName(pos protocol.BlockPos) string {
	if a.blockNames == nil {
		return "unknown"
	}
	name, ok := a.blockNames.Block(pos)
	if !ok || name == "" {
		return "unknown"
	}
	return strings.TrimPrefix(name, "minecraft:")
}

func skillOrIdle(name string) string {
	if name == "" {
		return "idle"
	}
	return name
}

func round2(v float32) float64 { return math.Round(float64(v)*100) / 100 }

func blockPos(v mgl32.Vec3) protocol.BlockPos {
	return protocol.BlockPos{int32(math.Floor(float64(v[0]))), int32(math.Floor(float64(v[1]))), int32(math.Floor(float64(v[2])))}
}
