package skill

import (
	"context"
	"errors"
	"maps"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

// Item IDs and the chest hash are the lab server's, as the spike recorded them.
const (
	idDirt        = 3
	idCobblestone = 4
	idOakLog      = 5
	idWoodenPick  = 312
	idGravel      = 6
	idCoal        = 7
	idOakPlanks   = 20
	idGlass       = 21
	idTorch       = 22
	idSapling     = 41
	idComparator  = 42
	idNetherrack  = 44
	chestHash     = 3162850062
	blockHash     = 777
)

var itemTable = []protocol.ItemEntry{
	{Name: "minecraft:dirt", RuntimeID: idDirt},
	{Name: "minecraft:cobblestone", RuntimeID: idCobblestone},
	{Name: "minecraft:oak_log", RuntimeID: idOakLog},
	{Name: "minecraft:gravel", RuntimeID: idGravel},
	{Name: "minecraft:coal", RuntimeID: idCoal},
	{Name: "minecraft:oak_planks", RuntimeID: idOakPlanks},
	{Name: "minecraft:glass", RuntimeID: idGlass},
	{Name: "minecraft:torch", RuntimeID: idTorch},
	{Name: "minecraft:oak_sapling", RuntimeID: idSapling},
	{Name: "minecraft:comparator", RuntimeID: idComparator},
	{Name: "minecraft:netherrack", RuntimeID: idNetherrack},
	// The server lists the block too, as an item no chest can hold.
	{Name: "minecraft:unpowered_comparator", RuntimeID: 43},
	{Name: "minecraft:wooden_pickaxe", RuntimeID: idWoodenPick},
	{Name: "minecraft:iron_axe", RuntimeID: idAxe},
	{Name: "minecraft:wooden_sword", RuntimeID: 300},
	{Name: "minecraft:iron_sword", RuntimeID: 301},
	{Name: "minecraft:bread", RuntimeID: 340},
	{Name: "minecraft:cooked_beef", RuntimeID: 341},
	{Name: "minecraft:stone_sword", RuntimeID: 343},
	{Name: "minecraft:iron_helmet", RuntimeID: 400},
	{Name: "minecraft:iron_chestplate", RuntimeID: 401},
	{Name: "minecraft:iron_leggings", RuntimeID: 402},
	{Name: "minecraft:iron_boots", RuntimeID: 403},
	{Name: "minecraft:diamond_chestplate", RuntimeID: 404},
	{Name: "minecraft:iron_pickaxe", RuntimeID: 410},
}

// simWorld is the block map the skills and the simulated server share.
type simWorld map[protocol.BlockPos]string

func (w simWorld) Block(p protocol.BlockPos) (string, bool) { n, ok := w[p]; return n, ok }

func (w simWorld) BlockHash(p protocol.BlockPos) (uint32, bool) {
	switch name := w[p]; name {
	case "chest":
		return chestHash, true
	case "", "air":
		return 0, false
	default:
		return blockHash, true
	}
}

// platform lays a dirt floor at y=0 over [x0,x1]x[z0,z1] with air above it.
func (w simWorld) platform(x0, x1, z0, z1 int32) {
	for x := x0; x <= x1; x++ {
		for z := z0; z <= z1; z++ {
			w[protocol.BlockPos{x, 0, z}] = "dirt"
			for y := int32(1); y <= 6; y++ {
				w[protocol.BlockPos{x, y, z}] = "air"
			}
		}
	}
}

// fill replaces the cells of a box.
func (w simWorld) fill(name string, x0, y0, z0, x1, y1, z1 int32) {
	for x := x0; x <= x1; x++ {
		for y := y0; y <= y1; y++ {
			for z := z0; z <= z1; z++ {
				w[protocol.BlockPos{x, y, z}] = name
			}
		}
	}
}

func (w simWorld) count(name string) int {
	n := 0
	for _, b := range w {
		if b == name {
			n++
		}
	}
	return n
}

var errWire = errors.New("wire down")

type slotStack struct {
	item  int32
	count int
	id    int32
}

type drop struct {
	at   mgl32.Vec3
	item int32
	age  int
}

// rig is a real actuator and belief tracker wired to a simulated server. The
// server breaks a block 23 ticks after a Start, drops its item, picks the drop
// up ten ticks later within 1.5 blocks, opens chests and answers item
// requests, so the skills run against the same packets they would in a
// session. Its faults are switches the tests set.
type rig struct {
	// slideDrops leaves each drop against the far side of its cell, and picks
	// it up only within the reach the server has.
	slideDrops bool

	*act.Actuator
	t       *testing.T
	world   simWorld
	tracker *belief.Tracker

	pending []packet.Packet
	inv     [36]slotStack
	nextID  int32

	lastTick uint64
	ticks    int // PlayerAuthInputs seen
	jumps    int // inputs that started a jump
	breaking *breakSession
	drops    []drop
	breaks   int
	// cleared lists every cell the server emptied, in order, so a test can
	// check what the unit opened.
	cleared []protocol.BlockPos
	falls   []fall
	// fallDelay is how many ticks unsupported gravel waits before it falls.
	fallDelay int
	// fallFlight is how many ticks a falling column spends in the air, its
	// cells empty, before it lands.
	fallFlight int
	aborts     int
	held       int // last MobEquipment hotbar slot, -1 before one

	// chest is the chest every test that never names a position talks to;
	// chests holds the others, so a haul can have several.
	chest      *[27]slotStack
	chests     map[protocol.BlockPos]*[27]slotStack
	opened     *[27]slotStack
	fills      []timedFill
	takeStatus []uint8 // answers to the next withdraws, in order
	takes      int
	places     int
	placed     int // blocks the server accepted on a top face
	// placeClicks counts the use-item clicks on a block face, accepted or
	// not, so a test can see how often a placement was attempted.
	placeClicks int
	maxRise     float32
	chestAt     protocol.BlockPos
	window      byte
	opens       int
	clicks      int // chest-open clicks the skill sent
	sneaking    bool
	chestClicks int // chest clicks the server received, ignored ones included
	requests    int
	chestClosed bool

	refusePickups bool
	// refuseWear turns every armour request down.
	refuseWear bool
	// renumberUnworn gives a piece a new stack ID as it is taken off.
	renumberUnworn bool
	// ignoreInventory leaves a request for the inventory screen unanswered.
	ignoreInventory bool
	wearRequests    int
	// leafDropEvery makes every nth broken leaf block drop a sapling; zero
	// means none do.
	leafDropEvery int
	leafBreaks    int
	stallBreaks   bool
	// slowBreak and slowPickup stand in for a loaded server: inputs it takes
	// to finish a break, and age a drop must reach before it can be taken.
	// Zero is a healthy server. slowOnly, when set, limits slowBreak to
	// blocks of that name.
	slowBreak  int
	slowPickup int
	slowOnly   string
	// openDelay holds the ContainerOpen back this many inputs after the
	// first click; re-clicks do not restart it.
	openDelay   int
	openIn      int
	openFor     protocol.BlockPos
	staleSlots  map[int]slotStack // chest slots the server has but the content hides
	failWriteAt int               // writes fail once this many inputs were sent
	ignoreOpen  bool
	// ignoreFirstOpens swallows the first n chest clicks, as a click sent
	// right after a join can be swallowed.
	ignoreFirstOpens int
	dropResponses    bool
	// creative stands in for a creative unit's take from the creative
	// inventory, which the actuator tests cover on the wire: a placement of
	// an item the hotbar lacks first finds a stack of it there.
	creative   bool
	rejectWith uint8
	correctAt  int
	correctBy  mgl32.Vec3
	// onWrite sees each packet the unit writes and, returning true, keeps it
	// from the rig's own server: a server that answers from its own goroutine
	// (creative takes) hooks in here.
	onWrite func(packet.Packet) bool
	// onBed answers a click on a bed, which the rig otherwise treats as a
	// placement against it.
	onBed func(*protocol.UseItemTransactionData)
	// onTick runs after each input the rig has answered, outside the
	// actuator's lock, so it may send packets back.
	onTick func()
	// onPlaced sees each block a click put down, with the click and the look.
	onPlaced func(u *protocol.UseItemTransactionData, at protocol.BlockPos, yaw float32)
	// alsoPlaces are items the rig's server places for one test only: others
	// rely on it ignoring them.
	alsoPlaces map[int32]string
	// moreCreative are creative items of one test only, by item ID.
	moreCreative map[int32]uint32
	// onUse answers every click on a block in place of the rig's own server.
	onUse func(*protocol.UseItemTransactionData)
	// lags makes the server judge a placement by where the unit was one input
	// earlier; refused counts the ones into avoid it turned down for that.
	lags           bool
	behind, latest mgl32.Vec3
	avoid          protocol.BlockPos
	refused        int
	// open is the cell of a finished break not yet aborted: a real server
	// destroys what is put back there. doomed counts placements into it.
	open   *protocol.BlockPos
	doomed int
	// inventoryOpen says the unit has its own inventory screen up.
	inventoryOpen bool
	// worn is the armour and then the offhand, and resends has an opened
	// chest send everything carried again, as the server does.
	worn    [5]slotStack
	resends bool
	// unsent is the windows an opened chest does not send again.
	unsent map[uint32]bool
}

// timedFill puts a stack in a chest slot once the unit has sent that many
// inputs, as another unit's deposit would.
type timedFill struct {
	tick  int
	chest *[27]slotStack
	slot  int
	stack slotStack
}

// fall is a block that was left unsupported and lands a few ticks later.
type fall struct {
	at     protocol.BlockPos
	left   int
	flying []string
}

// statusScreenShut is what the server answers a move with no screen open.
const statusScreenShut = 49

// statusNoSlot is what the server answers a move onto a slot the screen shown
// does not have, such as armour while a chest is open.
const statusNoSlot = 50

type breakSession struct {
	pos  protocol.BlockPos
	left int
}

func newRig(t *testing.T, w simWorld, feet mgl32.Vec3) *rig {
	t.Helper()
	r := &rig{t: t, world: w, nextID: 100, held: -1, window: 2, chestClosed: true, chest: new([27]slotStack), chests: map[protocol.BlockPos]*[27]slotStack{}}
	r.tracker = belief.New(time.Now)
	r.tracker.Spawn(1, feet.Add(mgl32.Vec3{0, 1.62, 0}), 0, 0, 0)
	r.tracker.ItemNames(itemTable)
	r.Actuator = act.New(r, 1, act.Pose{Feet: feet, OnGround: true}, path.NewSolid(w))
	r.Actuator.ItemNames(itemTable)
	return r
}

// give puts a stack in an inventory slot and tells the tracker and the
// actuator, which keeps its own view of window 0 for placements.
func (r *rig) give(slot int, item int32, count int) {
	r.nextID++
	r.inv[slot] = slotStack{item, count, r.nextID}
	r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: instance(r.inv[slot])})
}

func instance(s slotStack) protocol.ItemInstance {
	if s.count == 0 {
		return protocol.ItemInstance{}
	}
	return protocol.ItemInstance{
		StackNetworkID: s.id,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: s.item}, Count: uint16(s.count)},
	}
}

func (r *rig) self() belief.Snapshot { return r.tracker.Snapshot() }

func (r *rig) have(name string) int {
	n := 0
	for _, it := range r.self().Inventory {
		if it.Name == name {
			n += it.Count
		}
	}
	return n
}

// WritePacket queues what the unit sent; the server answers once the actuator
// has released its lock, because replies call back into it.
func (r *rig) WritePacket(pk packet.Packet) error {
	if r.failWriteAt > 0 && r.ticks >= r.failWriteAt {
		return errWire
	}
	if r.onWrite != nil && r.onWrite(pk) {
		return nil
	}
	if in, ok := pk.(*packet.Interact); ok && in.ActionType == packet.InteractActionOpenInventory {
		// Answered from another goroutine: the unit waits for the window
		// while it is still writing.
		if r.ignoreInventory {
			return nil
		}
		r.inventoryOpen = true
		go r.send(&packet.ContainerOpen{WindowID: 0, ContainerType: 0xff, ContainerEntityUniqueID: -1})
		return nil
	}
	r.pending = append(r.pending, pk)
	return nil
}

// screenShut says a request on the unit's own slots would be refused: the
// server answers one only while the inventory or a container is shown.
func (r *rig) screenShut() bool { return !r.inventoryOpen && r.chestClosed }

func (r *rig) Tick(in act.Input) error {
	err := r.Actuator.Tick(in)
	r.pump()
	if r.onTick != nil {
		r.onTick()
	}
	return err
}

func (r *rig) OpenChest(pos protocol.BlockPos, face int32, hotbar int, held belief.Item, hash uint32) error {
	r.clicks++
	err := r.Actuator.OpenChest(pos, face, hotbar, held, hash)
	r.pump()
	return err
}

func (r *rig) PlaceOnTop(against protocol.BlockPos, hotbar int, held belief.Item, hash uint32) error {
	err := r.Actuator.PlaceOnTop(against, hotbar, held, hash)
	r.pump()
	return err
}

func (r *rig) PlaceBlock(target protocol.BlockPos, item string) error {
	if r.creative {
		r.stock(item)
	}
	err := r.Actuator.PlaceBlock(target, item)
	r.pump()
	return err
}

func (r *rig) stock(item string) {
	var id int32
	for _, e := range itemTable {
		if e.Name == "minecraft:"+item {
			id = int32(e.RuntimeID)
		}
	}
	for _, s := range r.inv[:9] {
		if s.item == id && s.count > 0 {
			return
		}
	}
	for i := range r.inv[:9] {
		if r.inv[i].count == 0 {
			r.give(i, id, 64)
			return
		}
	}
}

func (r *rig) Hold(item string, n int) error {
	err := r.Actuator.Hold(item, n)
	r.pump()
	return err
}

func (r *rig) Equip(from belief.Item, slot int) (int32, error) {
	id, err := r.Actuator.Equip(from, slot)
	r.pump()
	return id, err
}

func (r *rig) Deposit(from belief.Item, count int, to byte) (int32, error) {
	id, err := r.Actuator.Deposit(from, count, to)
	r.pump()
	return id, err
}

func (r *rig) Withdraw(fromSlot byte, count int, to belief.Item, toSlot int) (int32, error) {
	id, err := r.Actuator.Withdraw(fromSlot, count, to, toSlot)
	r.pump()
	return id, err
}

// chestFor returns the chest at a position, creating it empty.
func (r *rig) chestFor(pos protocol.BlockPos) *[27]slotStack {
	if pos == chestPos {
		return r.chest
	}
	c, ok := r.chests[pos]
	if !ok {
		c = new([27]slotStack)
		r.chests[pos] = c
	}
	return c
}

// fillAt schedules a stack to appear in a chest after the unit has sent tick inputs.
func (r *rig) fillAt(tick int, pos protocol.BlockPos, slot int, s slotStack) {
	r.fills = append(r.fills, timedFill{tick, r.chestFor(pos), slot, s})
}

func (r *rig) CloseContainer() error {
	err := r.Actuator.CloseContainer()
	r.pump()
	return err
}

func (r *rig) SelectHotbar(slot int, item belief.Item) error {
	err := r.Actuator.SelectHotbar(slot, item)
	r.pump()
	return err
}

func (r *rig) send(pk packet.Packet) {
	r.Actuator.Apply(pk)
	r.tracker.Apply(pk)
}

func (r *rig) pump() {
	for len(r.pending) > 0 {
		pk := r.pending[0]
		r.pending = r.pending[1:]
		switch p := pk.(type) {
		case *packet.PlayerAuthInput:
			r.onInput(p)
		case *packet.MobEquipment:
			r.held = int(p.HotBarSlot)
		case *packet.InventoryTransaction:
			r.onClick(p)
		case *packet.ItemStackRequest:
			r.onRequest(p)
		case *packet.ContainerClose:
			r.chestClosed, r.inventoryOpen = true, false
		}
	}
}

func (r *rig) onInput(p *packet.PlayerAuthInput) {
	if r.lastTick != 0 && p.Tick != r.lastTick+1 {
		r.t.Fatalf("tick %d followed %d: ticks must rise by one", p.Tick, r.lastTick)
	}
	r.lastTick = p.Tick
	r.behind, r.latest = r.latest, p.Position.Sub(mgl32.Vec3{0, 1.62, 0})
	r.ticks++
	r.sneaking = p.InputData.Load(packet.InputFlagSneaking)
	if p.InputData.Load(packet.InputFlagStartJumping) {
		r.jumps++
	}

	due := r.fills[:0]
	for _, f := range r.fills {
		if r.ticks < f.tick {
			due = append(due, f)
			continue
		}
		f.chest[f.slot] = f.stack
		if !r.chestClosed && r.opened == f.chest {
			r.send(&packet.InventorySlot{WindowID: uint32(r.window), Slot: uint32(f.slot), NewItem: instance(f.stack)})
		}
	}
	r.fills = due

	if acts, ok := p.BlockActions.Value(); ok {
		for _, a := range acts {
			switch a.Action {
			case protocol.PlayerActionStartBreak:
				eye := r.Actuator.Pose().Feet.Add(mgl32.Vec3{0, 1.62, 0})
				if centre := (mgl32.Vec3{float32(a.BlockPos.X()) + 0.5, float32(a.BlockPos.Y()) + 0.5, float32(a.BlockPos.Z()) + 0.5}); centre.Sub(eye).Len() > 5.5 {
					continue
				}
				left := 23
				if r.slowBreak > 0 && (r.slowOnly == "" || r.world[a.BlockPos] == r.slowOnly) {
					left = r.slowBreak
				}
				r.open, r.breaking = nil, &breakSession{pos: a.BlockPos, left: left}
			case protocol.PlayerActionAbortBreak:
				r.open, r.breaking = nil, nil
				r.aborts++
			}
		}
	}
	if b := r.breaking; b != nil {
		if b.left--; b.left == 0 && !r.stallBreaks {
			r.onBroken(b.pos)
			r.open, r.breaking = &b.pos, nil
		}
	}
	if r.openIn > 0 {
		if r.openIn--; r.openIn == 0 {
			r.openChestNow(r.openFor)
		}
	}

	live := r.falls[:0]
	for _, f := range r.falls {
		if f.left--; f.left > 0 {
			live = append(live, f)
			continue
		}
		switch {
		case f.flying != nil:
			r.land(f.at, f.flying)
		case r.fallFlight > 0:
			f.flying, f.left = r.lift(f.at), r.fallFlight
			live = append(live, f)
		default:
			r.settle(f.at)
		}
	}
	r.falls = live

	pose := r.Actuator.Pose()
	kept := r.drops[:0]
	for _, d := range r.drops {
		// The server keeps offering a drop to anyone who comes within range
		// until it despawns, so a drop missed at first can still be taken.
		ready := 10
		if r.slowPickup > 0 {
			ready = r.slowPickup
		}
		if d.age++; d.age >= ready {
			dx, dz := float64(d.at.X()-pose.Feet.X()), float64(d.at.Z()-pose.Feet.Z())
			within := math.Hypot(dx, dz) <= 1.5
			if r.slideDrops {
				// The server takes what overlaps the unit's box grown by
				// one block, which is measured along each axis.
				within = max(math.Abs(dx), math.Abs(dz)) <= 1.425
			}
			if !r.refusePickups && within && math.Abs(float64(d.at.Y()-pose.Feet.Y())) <= 1 {
				r.pickUp(d.item)
				continue
			}
		}
		kept = append(kept, d)
	}
	r.drops = kept

	if r.correctAt > 0 && r.ticks == r.correctAt {
		pos := pose.Feet.Add(mgl32.Vec3{0, 1.62, 0}).Add(r.correctBy)
		r.send(&packet.CorrectPlayerMovePrediction{Position: pos, OnGround: true})
	}
}

func (r *rig) onBroken(pos protocol.BlockPos) {
	name := r.world[pos]
	r.world[pos] = "air"
	r.breaks++
	r.cleared = append(r.cleared, pos)
	if falling(r.world[protocol.BlockPos{pos.X(), pos.Y() + 1, pos.Z()}]) {
		r.falls = append(r.falls, fall{at: pos, left: max(r.fallDelay, 4)})
	}
	drops := map[string]int32{"stone": idCobblestone, "oak_log": idOakLog, "dirt": idDirt, "cobblestone": idCobblestone, "gravel": idGravel, "coal_ore": idCoal,
		"iron_ore": idRawIron, "diamond_ore": idDiamond}
	if name == "oak_leaves" && r.leafDropEvery > 0 {
		if r.leafBreaks++; r.leafBreaks%r.leafDropEvery == 0 {
			drops[name] = idSapling
		}
	}
	if item, ok := drops[name]; ok {
		// An item falls to the first solid block under it.
		y := pos.Y()
		for ; y > -64; y-- {
			if n := r.world[protocol.BlockPos{pos.X(), y - 1, pos.Z()}]; n != "air" {
				break
			}
		}
		at := mgl32.Vec3{float32(pos.X()) + 0.5, float32(y), float32(pos.Z()) + 0.5}
		if r.slideDrops {
			// A real drop is thrown and slides to the side of its cell.
			feet := r.Actuator.Pose().Feet
			for _, axis := range []int{0, 2} {
				if d := at[axis] - feet[axis]; math.Abs(float64(d)) > 0.5 {
					at[axis] += float32(math.Copysign(0.375, float64(d)))
				}
			}
		}
		r.drops = append(r.drops, drop{at: at, item: item})
	}
}

func falling(name string) bool { return name == "gravel" || name == "sand" }

// settle drops the falling blocks above a emptied cell by one, as gravity
// does: the block lands in the cell and the column above follows.
func (r *rig) settle(at protocol.BlockPos) {
	for y := at.Y(); ; y++ {
		cell, above := protocol.BlockPos{at.X(), y, at.Z()}, protocol.BlockPos{at.X(), y + 1, at.Z()}
		if r.world[cell] != "air" || !falling(r.world[above]) {
			return
		}
		r.world[cell], r.world[above] = r.world[above], "air"
	}
}

// lift takes the falling column above an emptied cell off the world, as the
// server does when it turns the blocks into falling entities.
func (r *rig) lift(at protocol.BlockPos) []string {
	flying := []string{}
	for y := at.Y() + 1; ; y++ {
		cell := protocol.BlockPos{at.X(), y, at.Z()}
		if !falling(r.world[cell]) {
			return flying
		}
		flying = append(flying, r.world[cell])
		r.world[cell] = "air"
	}
}

// land puts a lifted column back down from the emptied cell up, one block in
// each empty cell.
func (r *rig) land(at protocol.BlockPos, flying []string) {
	for y := at.Y(); len(flying) > 0; y++ {
		cell := protocol.BlockPos{at.X(), y, at.Z()}
		if r.world[cell] == "air" {
			r.world[cell], flying = flying[0], flying[1:]
		}
	}
}

// pickUp announces a collected item the way the server does: as a
// transaction on window 0, not a slot update.
func (r *rig) pickUp(item int32) {
	slot := -1
	for i, s := range r.inv {
		if s.item == item && s.count > 0 && s.count < 64 {
			slot = i
			break
		}
	}
	for i := 0; slot < 0 && i < len(r.inv); i++ {
		if r.inv[i].count == 0 {
			slot = i
		}
	}
	if slot < 0 {
		return
	}
	r.nextID++
	old := r.inv[slot]
	r.inv[slot] = slotStack{item, old.count + 1, r.nextID}
	r.send(&packet.InventoryTransaction{
		TransactionData: &protocol.NormalTransactionData{},
		Actions: []protocol.InventoryAction{{
			SourceType: protocol.InventoryActionSourceContainer, WindowID: protocol.Option(int8(0)),
			InventorySlot: uint32(slot), OldItem: instance(old), NewItem: instance(r.inv[slot]),
		}},
	})
}

func (r *rig) onClick(p *packet.InventoryTransaction) {
	u, ok := p.TransactionData.(*protocol.UseItemTransactionData)
	if !ok {
		return
	}
	if r.onUse != nil {
		r.onUse(u)
		return
	}
	if r.onBed != nil && strings.HasSuffix(r.world[u.BlockPosition], "bed") {
		r.onBed(u)
		return
	}
	// A sneaking click places against a chest instead of opening it.
	if r.world[u.BlockPosition] != "chest" || r.sneaking {
		r.onPlace(u)
		return
	}
	eye := r.Actuator.Pose().Feet.Add(mgl32.Vec3{0, 1.62, 0})
	centre := mgl32.Vec3{float32(u.BlockPosition.X()) + 0.5, float32(u.BlockPosition.Y()) + 0.5, float32(u.BlockPosition.Z()) + 0.5}
	hash, _ := r.world.BlockHash(u.BlockPosition)
	if centre.Sub(eye).Len() > 6 || u.BlockRuntimeID != hash || hash == 0 {
		return
	}
	r.chestClicks++
	if r.ignoreOpen {
		return
	}
	if r.chestClicks <= r.ignoreFirstOpens {
		return
	}
	if r.openDelay > 0 {
		// One late answer, already in flight, is not pushed back by a re-click.
		if r.openIn == 0 {
			r.openIn, r.openFor = r.openDelay, u.BlockPosition
		}
		return
	}
	r.openChestNow(u.BlockPosition)
}

// onPlace is the server placing a block on a top face. It refuses what the
// real one does: an air or unknown target, a cell the unit's body overlaps, a
// click out of reach or a held stack that is not the one named.
func (r *rig) onPlace(u *protocol.UseItemTransactionData) {
	r.placeClicks++
	blocks := map[int32]string{idDirt: "dirt", idCobblestone: "cobblestone", idOakPlanks: "oak_planks", idGlass: "glass", idTorch: "torch", idSapling: "oak_sapling", idComparator: "unpowered_comparator", idNetherrack: "netherrack"}
	for name, id := range extraBlocks {
		blocks[id] = name
	}
	maps.Copy(blocks, r.alsoPlaces)
	pose := r.Actuator.Pose()
	offsets := map[int32][3]int32{0: {0, -1, 0}, 1: {0, 1, 0}, 2: {0, 0, -1}, 3: {0, 0, 1}, 4: {-1, 0, 0}, 5: {1, 0, 0}}
	off := offsets[u.BlockFace]
	at := protocol.BlockPos{u.BlockPosition.X() + off[0], u.BlockPosition.Y() + off[1], u.BlockPosition.Z() + off[2]}
	stack := &r.inv[u.HotBarSlot]
	name, placeable := blocks[stack.item]
	if !placeable || stack.count == 0 || u.HeldItem.Stack.NetworkID != stack.item ||
		r.world[u.BlockPosition] == "" || r.world[u.BlockPosition] == "air" || r.world[at] != "air" && r.world[at] != "vine" {
		return
	}
	// A bucket is named for what it leaves behind.
	if name == "water_bucket" {
		name = "water"
	}
	// A seed takes only on top of farmland.
	if crop, ok := sownAs[name]; ok {
		if u.BlockFace != 1 || r.world[u.BlockPosition] != "farmland" {
			return
		}
		name = crop
	}
	// The server also refuses a click quoting a stack as it used to be.
	if u.HeldItem.StackNetworkID != stack.id || int(u.HeldItem.Stack.Count) != stack.count {
		return
	}
	if hash, _ := r.world.BlockHash(u.BlockPosition); u.BlockRuntimeID != hash {
		return
	}
	if r.open != nil && *r.open == at {
		r.doomed++
	}
	if r.lags {
		// A click can be judged before the input that carried the unit clear.
		pose.Feet = r.behind
		if at == r.avoid && math.Abs(float64(pose.Feet.X())-float64(at.X())-0.5) < 0.8 &&
			math.Abs(float64(pose.Feet.Z())-float64(at.Z())-0.5) < 0.8 {
			r.refused++
		}
	}
	overlapX := math.Abs(float64(pose.Feet.X())-float64(at.X())-0.5) < 0.8
	overlapZ := math.Abs(float64(pose.Feet.Z())-float64(at.Z())-0.5) < 0.8
	// A ladder is a thin plate on the face it was clicked from, so a unit
	// pressed against its own column has room for the next one.
	if name == "ladder" {
		overlapX = overlapX && ladderTouches(pose.Feet.X(), at.X(), off[0])
		overlapZ = overlapZ && ladderTouches(pose.Feet.Z(), at.Z(), off[2])
	}
	if overlapX && overlapZ && pose.Feet.Y() < float32(at.Y())+1 && pose.Feet.Y()+1.8 > float32(at.Y()) {
		return
	}
	// A unit jumping in its own column never got up if a block stands where its
	// body would pass, whatever it predicted for itself.
	if own := cellOf(pose.Feet); !pose.OnGround && own.X() == at.X() && own.Z() == at.Z() && pose.Feet.Y() >= float32(at.Y())+1 {
		if in := r.world[up(at, 1)]; in != "" && !path.Passable(in) {
			return
		}
	}
	r.world[at] = name
	r.placed++
	if r.onPlaced != nil {
		r.onPlaced(u, at, pose.Yaw)
	}
	if rise := pose.Feet.Y() - float32(at.Y()); rise > r.maxRise {
		r.maxRise = rise
	}
	stack.count--
	if stack.count == 0 {
		*stack = slotStack{}
		// A poured bucket stays in its slot, empty.
		if !r.creative && blocks[u.HeldItem.Stack.NetworkID] == "water_bucket" {
			r.nextID++
			*stack = slotStack{idBucket, 1, r.nextID}
		}
	}
	r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(u.HotBarSlot), NewItem: instance(*stack)})
}

// ladderTouches says a body half 0.3 wide reaches, along one axis, into a
// ladder's plate. off is the clicked face's step from the wall to the ladder,
// zero along the axis the plate is as wide as the cell.
func ladderTouches(feet float32, at, off int32) bool {
	d := float64(feet) - float64(at)
	switch off {
	case -1:
		return d+0.3 > 1-0.1875+0.001
	case 1:
		return d-0.3 < 0.1875-0.001
	}
	return true
}

func (r *rig) openChestNow(pos protocol.BlockPos) {
	r.opens++
	r.window += 5
	r.chestAt = pos
	r.opened = r.chestFor(pos)
	r.chestClosed = false
	r.send(&packet.ContainerOpen{WindowID: r.window, ContainerPosition: pos, ContainerEntityUniqueID: -1})
	content := make([]protocol.ItemInstance, len(r.opened))
	for i, s := range r.opened {
		content[i] = instance(s)
	}
	r.send(&packet.InventoryContent{WindowID: uint32(r.window), Content: content})
	for i, st := range r.staleSlots {
		r.opened[i] = st
	}
	if r.resends {
		own := make([]protocol.ItemInstance, len(r.inv))
		for i, s := range r.inv {
			own[i] = instance(s)
		}
		if !r.unsent[0] {
			r.send(&packet.InventoryContent{WindowID: 0, Content: own})
		}
		armour := make([]protocol.ItemInstance, 4)
		for i := range armour {
			armour[i] = instance(r.worn[i])
		}
		if !r.unsent[protocol.WindowIDArmour] {
			r.send(&packet.InventoryContent{WindowID: protocol.WindowIDArmour, Content: armour})
		}
		if !r.unsent[protocol.WindowIDOffHand] {
			r.send(&packet.InventoryContent{WindowID: protocol.WindowIDOffHand, Content: []protocol.ItemInstance{instance(r.worn[4])}})
		}
	}
}

func (r *rig) onRequest(p *packet.ItemStackRequest) {
	r.requests++
	if r.dropResponses {
		return
	}
	for _, req := range p.Requests {
		if tk, ok := req.Actions[0].(*protocol.TakeStackRequestAction); ok {
			r.onTake(req.RequestID, tk)
			continue
		}
		pl, ok := req.Actions[0].(*protocol.PlaceStackRequestAction)
		if !ok {
			continue
		}
		own := pl.Source.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory &&
			(pl.Destination.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory ||
				pl.Destination.Container.ContainerID == protocol.ContainerArmor)
		if own && r.screenShut() {
			r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: statusScreenShut, RequestID: req.RequestID}}})
			continue
		}
		if id := pl.Source.Container.ContainerID; id == protocol.ContainerArmor || id == protocol.ContainerOffhand {
			r.onUnequip(req.RequestID, pl)
			continue
		}
		if pl.Destination.Container.ContainerID == protocol.ContainerArmor {
			r.onWear(req.RequestID, pl)
			continue
		}
		if pl.Source.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory &&
			pl.Destination.Container.ContainerID == protocol.ContainerCombinedHotBarAndInventory {
			r.onMove(req.RequestID, pl)
			continue
		}
		src, dst := &r.inv[pl.Source.Slot], &r.opened[pl.Destination.Slot]
		n := int(pl.Count)
		status := uint8(0)
		switch {
		case r.rejectWith != 0:
			status = r.rejectWith
		case chestClosedFor(r) || src.id != pl.Source.StackNetworkID || src.count < n:
			status = act.StatusBadSource
		case dst.count > 0 && (dst.item != src.item || dst.count+n > 64):
			status = act.StatusOccupied
		}
		if status != 0 {
			r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: status, RequestID: req.RequestID}}})
			continue
		}
		if dst.count == 0 {
			dst.item, dst.id = src.item, src.id
			if n < src.count {
				r.nextID++
				dst.id = r.nextID
			}
		}
		r.places++
		dst.count += n
		src.count -= n
		if src.count == 0 {
			*src = slotStack{}
		}
		r.send(&packet.InventorySlot{WindowID: uint32(r.window), Slot: uint32(pl.Destination.Slot), NewItem: instance(*dst)})
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
			RequestID: req.RequestID,
			ContainerInfo: []protocol.StackResponseContainerInfo{
				{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
					SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Source.Slot, Count: byte(src.count), StackNetworkID: src.id}}},
				{Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity},
					SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id}}},
			},
		}}})
	}
}

// wearBody puts a stack on the body, 4 being the offhand.
func (r *rig) wearBody(slot int, item int32) {
	r.nextID++
	r.worn[slot] = slotStack{item, 1, r.nextID}
	r.send(r.bodyUpdate(slot))
}

func (r *rig) bodyUpdate(slot int) packet.Packet {
	if slot == 4 {
		return &packet.InventorySlot{WindowID: protocol.WindowIDOffHand, Slot: 0, NewItem: instance(r.worn[slot])}
	}
	return &packet.InventorySlot{WindowID: protocol.WindowIDArmour, Slot: uint32(slot), NewItem: instance(r.worn[slot])}
}

// onUnequip answers a piece taken off as the server does: the body slot is
// emptied first, and only then does the answer name the stack that moved.
func (r *rig) onUnequip(id int32, pl *protocol.PlaceStackRequestAction) {
	slot, container := int(pl.Source.Slot), pl.Source.Container.ContainerID
	if container == protocol.ContainerOffhand {
		slot = 4
	}
	dst := &r.inv[pl.Destination.Slot]
	if !r.inventoryOpen || r.refuseWear || r.worn[slot].id != pl.Source.StackNetworkID || dst.count != 0 {
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: statusNoSlot, RequestID: id}}})
		return
	}
	*dst, r.worn[slot] = r.worn[slot], slotStack{}
	if r.renumberUnworn {
		r.nextID++
		dst.id = r.nextID
	}
	r.send(r.bodyUpdate(slot))
	r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: id,
		ContainerInfo: []protocol.StackResponseContainerInfo{
			{Container: protocol.FullContainerName{ContainerID: container},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Source.Slot, Count: 0}}},
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id}}},
		},
	}}})
}

// onWear answers a piece put on: the armour slot and the inventory slot it
// left, with no slot update, as the server does.
func (r *rig) onWear(id int32, pl *protocol.PlaceStackRequestAction) {
	r.wearRequests++
	if !r.chestClosed || !r.inventoryOpen {
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: statusNoSlot, RequestID: id}}})
		return
	}
	src := &r.inv[pl.Source.Slot]
	if r.refuseWear || src.count == 0 || src.id != pl.Source.StackNetworkID {
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: act.StatusBadSource, RequestID: id}}})
		return
	}
	worn := src.id
	*src = slotStack{}
	r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: id,
		ContainerInfo: []protocol.StackResponseContainerInfo{
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerArmor},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Destination.Slot, Count: 1, StackNetworkID: worn}}},
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: pl.Source.Slot, Count: 0}}},
		},
	}}})
}

// onTake answers a withdraw the way the lab server does: the chest slot's
// update, then a response naming both slots, with no update for the unit's
// own slot. A whole stack keeps its ID; a split one gets a new ID.
func (r *rig) onTake(id int32, tk *protocol.TakeStackRequestAction) {
	r.takes++
	reply := func(status uint8) {
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: status, RequestID: id}}})
	}
	if len(r.takeStatus) > 0 {
		status := r.takeStatus[0]
		r.takeStatus = r.takeStatus[1:]
		if status != 0 {
			reply(status)
			return
		}
	}
	src, dst := &r.opened[tk.Source.Slot], &r.inv[tk.Destination.Slot]
	n := int(tk.Count)
	switch {
	case chestClosedFor(r) || src.count == 0 || src.id != tk.Source.StackNetworkID || src.count < n:
		reply(act.StatusBadSource)
		return
	// A tool never stacks.
	case dst.count > 0 && (dst.item != src.item || dst.id != tk.Destination.StackNetworkID || dst.count+n > 64 || src.item == idHoe || src.item == idStoneHoe):
		reply(act.StatusOccupied)
		return
	}
	moved := slotStack{src.item, n, src.id}
	if n < src.count {
		r.nextID++
		moved.id = r.nextID
	}
	if dst.count > 0 {
		moved = slotStack{dst.item, dst.count + n, dst.id}
	}
	*dst = moved
	src.count -= n
	if src.count == 0 {
		*src = slotStack{}
	}
	r.send(&packet.InventorySlot{WindowID: uint32(r.window), Slot: uint32(tk.Source.Slot), NewItem: instance(*src)})
	r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: id,
		ContainerInfo: []protocol.StackResponseContainerInfo{
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: tk.Source.Slot, Count: byte(src.count), StackNetworkID: src.id}}},
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo: []protocol.StackResponseSlotInfo{{Slot: tk.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id}}},
		},
	}}})
}

// onMove answers the unit rearranging its own inventory, which it does to
// hold a stack it is about to place. Both slots come back as window-0
// updates, because belief cannot rebuild an empty slot from the answer alone.
func (r *rig) onMove(id int32, pl *protocol.PlaceStackRequestAction) {
	src, dst := &r.inv[pl.Source.Slot], &r.inv[pl.Destination.Slot]
	n := int(pl.Count)
	reply := func(status uint8) {
		r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: status, RequestID: id}}})
	}
	switch {
	case src.id != pl.Source.StackNetworkID || src.count < n:
		reply(act.StatusBadSource)
		return
	case dst.count > 0 && (dst.item != src.item || dst.count+n > 64):
		reply(act.StatusOccupied)
		return
	}
	if dst.count == 0 {
		dst.item, dst.id = src.item, src.id
	}
	dst.count += n
	src.count -= n
	if src.count == 0 {
		*src = slotStack{}
	}
	r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(pl.Source.Slot), NewItem: instance(*src)})
	r.send(&packet.InventorySlot{WindowID: 0, Slot: uint32(pl.Destination.Slot), NewItem: instance(*dst)})
	r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: id,
		ContainerInfo: []protocol.StackResponseContainerInfo{
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				SlotInfo: []protocol.StackResponseSlotInfo{
					{Slot: pl.Source.Slot, Count: byte(src.count), StackNetworkID: src.id},
					{Slot: pl.Destination.Slot, Count: byte(dst.count), StackNetworkID: dst.id},
				}},
		},
	}}})
}

func chestClosedFor(r *rig) bool { return r.chestClosed }

// run steps a skill until it stops. It enforces the contract the runner
// relies on: a step that reports Running sent exactly one input.
func (r *rig) run(s Skill, maxTicks int) (Status, error) {
	r.t.Helper()
	for i := 0; i < maxTicks; i++ {
		before := r.ticks
		st, err := s.Step(context.Background(), r)
		sent := r.ticks - before
		if st == Running && sent != 1 {
			r.t.Fatalf("step %d: a running step sent %d inputs, want 1", i, sent)
		}
		if sent > 1 {
			r.t.Fatalf("step %d: sent %d inputs", i, sent)
		}
		if st != Running {
			return st, err
		}
	}
	r.t.Fatalf("%s still running after %d ticks", s.Name(), maxTicks)
	return Running, nil
}

type logLine struct {
	event  string
	fields map[string]any
}

type capture struct{ lines []logLine }

func (c *capture) Info(event string, fields map[string]any) {
	c.lines = append(c.lines, logLine{event, fields})
}
