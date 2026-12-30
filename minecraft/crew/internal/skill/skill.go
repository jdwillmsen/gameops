// Package skill holds the things a crew unit can be asked to do: walk, mine
// and fill a chest. A skill is a state machine that a runner steps once per
// tick; every step that reports Running has sent exactly one input, because
// the server expects one per tick while the unit is active.
package skill

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/scaffold"
)

type Status int

const (
	Running Status = iota
	Done
	Failed
)

// Actuator is what skills use of *act.Actuator.
type Actuator interface {
	Pose() act.Pose
	Tick(act.Input) error
	// Ticks counts the inputs sent so far.
	Ticks() uint64
	SelectHotbar(slot int, item belief.Item) error
	Attack(target uint64, slot int, held belief.Item) error
	// InteractEntity right-clicks an entity with the held stack.
	InteractEntity(target uint64, slot int, held belief.Item) error
	UseItem(slot int, held belief.Item) error
	// UseRocket lights a firework rocket, which pushes a gliding unit along
	// its look.
	UseRocket(slot int, held belief.Item) error
	ReleaseItem(slot int, held belief.Item) error
	PlaceOnTop(against protocol.BlockPos, hotbar int, held belief.Item, hash uint32) error
	// PlaceBlock places one of item at the target; it reports ErrItemMoving
	// while a stack it needs is still travelling to the hotbar.
	PlaceBlock(target protocol.BlockPos, item string) error
	OpenChest(pos protocol.BlockPos, face int32, hotbar int, held belief.Item, blockRuntimeID uint32) error
	// InteractBlock right-clicks any block that answers a use.
	InteractBlock(pos protocol.BlockPos, face int32, hotbar int, held belief.Item, blockRuntimeID uint32) error
	// StopSleeping leaves the bed the unit is in.
	StopSleeping() error
	Container() (open bool, windowID byte, pos protocol.BlockPos)
	ContainerContent() []protocol.ItemInstance
	ItemTable() map[string]int32
	Deposit(from belief.Item, count int, toSlot byte) (int32, error)
	Withdraw(fromSlot byte, count int, to belief.Item, toSlot int) (int32, error)
	Response(requestID int32) (status uint8, done bool)
	CloseContainer() error
	// Craft makes times crafts of an item and waits for the server's
	// answer, so it blocks the step for the moment the answer takes.
	Craft(item string, times int) (int, error)
	// Leap is the record of a jump over a gap. It belongs to the body, not to
	// whatever is walking it, so a wrapper passes it through.
	Leap() *act.Leap
}

type Skill interface {
	Name() string
	// Ready says whether the skill can start from this belief, with the reason
	// it cannot.
	Ready(belief.Snapshot) error
	// Step advances by one tick. A non-nil error comes with Failed.
	Step(ctx context.Context, a Actuator) (Status, error)
}

// Stopper is implemented by skills that leave server-side state behind when
// they are abandoned mid-run: an open chest window or a live break session.
// It must be called from the goroutine that steps the skill.
type Stopper interface {
	Stop(Actuator)
}

// Resumer is implemented by skills that can pick up again after the unit left
// them to fight. The runner stops the skill first when it is a Stopper, then
// calls Resume instead of Ready: Ready judges a fresh start, and a skill part
// way through no longer meets it. Resume forgets where in its steps the skill
// was and keeps what it has accomplished.
type Resumer interface {
	Resume()
}

// Progresser is implemented by skills that count their own work, for tasks
// whose progress is not one item's inventory count.
type Progresser interface {
	Progress() int
}

// Spender is implemented by skills that can tell, once over, that they got
// nothing done, so that doing the same again at once would be wasted: Spent
// when there is nothing left to do, Stalled when what stopped them may pass.
type Spender interface {
	Spent() bool
	Stalled() bool
}

// Logger is the part of crew's logger skills write to.
type Logger interface {
	Info(event string, fields map[string]any)
}

// Option configures a skill.
type Option func(*options)

// WithToolUpkeep has gathering tasks replace a worn or broken tool themselves,
// for a unit nothing else hands tools to.
func WithToolUpkeep() Option { return func(o *options) { o.upkeep = true } }

// WithUpkeepMemory keeps tool upkeep's backoff across the tasks of one unit.
func WithUpkeepMemory(m *UpkeepMemory) Option { return func(o *options) { o.memory = m } }

// WithTrapMemory keeps what failed climbs taught across the tasks of one unit.
func WithTrapMemory(m *TrapMemory) Option { return func(o *options) { o.traps = m } }

// UpkeepMemoryOf is the memory the options carry, or nil.
func UpkeepMemoryOf(opts ...Option) *UpkeepMemory {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o.memory
}

// UpkeepOf says whether the options ask for tool upkeep.
func UpkeepOf(opts ...Option) bool {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o.upkeep
}

type options struct {
	seeds  *seedFetch
	upkeep bool
	memory *UpkeepMemory
	traps  *TrapMemory
	log    Logger
	drops  DropSource
	groups []group
	hotbar bool
	guard  *Guard
	home   *protocol.BlockPos
	// anywhere names the items a hotbar-bound withdraw may put in any slot,
	// because a unit does not need to hold them to use them.
	anywhere map[string]bool
	wear     bool
	// policy is what of a material a task leaves with the unit.
	policy   *inventory.Policy
	scaffold *scaffold.Journal
	// keep names items, and how many of each, that a skill must not spend.
	keep map[string]int
	// hurried gives a chest that has not arrived only the short wait.
	hurried bool
}

// group is a budget of n items to take from any of names, best first.
type group struct {
	names []string
	n     int
}

// WithLogger sets where a skill reports what it observed.
func WithLogger(l Logger) Option { return func(o *options) { o.log = l } }

// Hurried is for a visit its caller retries and that holds other work up
// while it lasts: it does not sit out a late chunk.
func Hurried() Option { return func(o *options) { o.hurried = true } }

// WithHome sets where return_home walks to.
func WithHome(pos protocol.BlockPos) Option { return func(o *options) { o.home = &pos } }

// WithScaffold gives a skill the record of the unit's scaffold blocks.
func WithScaffold(j *scaffold.Journal) Option { return func(o *options) { o.scaffold = j } }

// ScaffoldOf is the record the options carry.
func ScaffoldOf(opts ...Option) (*scaffold.Journal, bool) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o.scaffold, o.scaffold != nil
}

// HomeOf is the home the options set.
func HomeOf(opts ...Option) (protocol.BlockPos, bool) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.home == nil {
		return protocol.BlockPos{}, false
	}
	return *o.home, true
}

// OneOf makes a withdraw take up to n items in all from the listed names,
// spending the budget on the first name the chest holds before the next. It is
// how a unit asks for the best sword there is, or any food, without knowing
// what is stocked.
func OneOf(n int, names ...string) Option {
	return func(o *options) { o.groups = append(o.groups, group{names: names, n: n}) }
}

// IntoHotbar keeps a withdraw's items on the hotbar, the only stacks a unit
// can hold, instead of anywhere in the inventory.
func IntoHotbar() Option { return func(o *options) { o.hotbar = true } }

// Anywhere lets a withdraw that keeps to the hotbar put these items in any
// inventory slot: armour and spare tools would only crowd the hotbar out.
func Anywhere(names ...string) Option {
	return func(o *options) {
		if o.anywhere == nil {
			o.anywhere = map[string]bool{}
		}
		for _, n := range names {
			o.anywhere[n] = true
		}
	}
}

// Keep stops a smelt burning the first n of an item as fuel: wood the unit
// still needs for tool handles is not fuel.
func Keep(n map[string]int) Option { return func(o *options) { o.keep = n } }

// Wear makes a withdraw put on carried armour wherever nothing is worn, while
// the chest is still open, when the actuator can.
func Wear() Option { return func(o *options) { o.wear = true } }

// Equipper is implemented by an actuator that can put a piece of armour on.
// It is separate from Actuator so a skill that never wears anything needs no
// stand-in for it.
type Equipper interface {
	// Equip moves one inventory stack onto an empty armour slot (0 helmet, 1
	// chest, 2 legs, 3 boots) and returns the request to poll with Response.
	Equip(from belief.Item, armourSlot int) (int32, error)
	// OpenInventory shows the unit's own inventory screen, which the server
	// requires before it moves anything onto an armour slot. It blocks for the
	// answer and reports whether the screen is up.
	OpenInventory() bool
}

var (
	errOverworld = errors.New("only the overworld is supported")
	errDimension = errors.New("only the overworld and the End are supported")
	// errDimensionChanged ends a walk whose goal was in the dimension it left.
	errDimensionChanged = errors.New("the unit changed dimension")
)

const (
	eyeHeight = 1.62
	// A wait that long is a fault, not slowness: 5 s at 20 ticks per second.
	waitTicks = 100
	// How long a unit stands for a tool in place of the one that broke. A server
	// that tops units up looks every 2 s, so this is five looks, with room for
	// one running behind.
	toolWait = 200
	// How long a skill waits for chunks a unit has only just joined beside: they
	// can take far longer than a server answer.
	chunkWaitTicks = 600
	// The longest a server may take to answer a chest open or a request. A
	// loaded server answers late; only silence for this long is a fault.
	answerTicks = 300
)

// walkable guards a skill that only moves: the Overworld and the End, whose
// terrain the unit holds and can plan across. Skills that act on the world stay
// Overworld only.
func walkable(s belief.Snapshot) error {
	if s.Dimension != packet.DimensionOverworld && s.Dimension != packet.DimensionEnd {
		return errDimension
	}
	return nil
}

func overworld(s belief.Snapshot) error {
	if s.Dimension != 0 {
		return errOverworld
	}
	return nil
}

// count totals the stacks of an item.
func count(s belief.Snapshot, item string) int {
	n := 0
	for _, it := range s.Inventory {
		if it.Name == item {
			n += it.Count
		}
	}
	return n
}

func cellOf(p mgl32.Vec3) protocol.BlockPos {
	// A unit standing on a floor sits at an exact integer height, which float
	// error can leave a hair below it.
	return protocol.BlockPos{int32(math.Floor(float64(p.X()))), int32(math.Floor(float64(p.Y()) + 0.01)), int32(math.Floor(float64(p.Z())))}
}

func centre(b protocol.BlockPos) mgl32.Vec3 {
	return mgl32.Vec3{float32(b.X()) + 0.5, float32(b.Y()) + 0.5, float32(b.Z()) + 0.5}
}

func eyeOf(feet mgl32.Vec3) mgl32.Vec3 { return feet.Add(mgl32.Vec3{0, eyeHeight, 0}) }

// standEye is the eye position of a unit standing in a feet cell.
func standEye(c protocol.BlockPos) mgl32.Vec3 {
	return eyeOf(mgl32.Vec3{float32(c.X()) + 0.5, float32(c.Y()), float32(c.Z()) + 0.5})
}

// lookAt gives the yaw and pitch, in degrees, that face a point from the eye.
func lookAt(eye, to mgl32.Vec3) (yaw, pitch float32) {
	d := to.Sub(eye)
	yaw = float32(math.Atan2(float64(-d.X()), float64(d.Z())) * 180 / math.Pi)
	pitch = float32(math.Atan2(float64(-d.Y()), math.Hypot(float64(d.X()), float64(d.Z()))) * 180 / math.Pi)
	return yaw, pitch
}

// faceToward picks the side of a block that faces a point.
func faceToward(b protocol.BlockPos, from mgl32.Vec3) int32 {
	d := from.Sub(centre(b))
	ax, ay, az := math.Abs(float64(d.X())), math.Abs(float64(d.Y())), math.Abs(float64(d.Z()))
	switch {
	case ay >= ax && ay >= az:
		if d.Y() > 0 {
			return 1
		}
		return 0
	case ax >= az:
		if d.X() > 0 {
			return 5
		}
		return 4
	}
	if d.Z() > 0 {
		return 3
	}
	return 2
}

func hasSuffix(name, tool string) bool { return name == tool || strings.HasSuffix(name, "_"+tool) }
