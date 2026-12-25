"""Six Colosseum redstone mechanisms: geometry, console triggers and expected states.

Coordinates are relative to a mechanism's origin; y 0 is its floor. A cell is
(x, y, z), a state is {cell: block}, and a step is (commands, seconds to wait).
Triggers only ever write blocks, so the director can run them with no player.
"""

import re

WALL, TRIM, LEAF, AIR = "stone_bricks", "chiseled_stone_bricks", "polished_blackstone", "air"
POWER = "redstone_block"


def sticky(facing):
    return f'sticky_piston ["facing_direction"={facing}]'


def repeater(input_side, delay=0):
    return f'unpowered_repeater ["minecraft:cardinal_direction"="{input_side}","repeater_delay"={delay}]'


class Mechanism:
    def __init__(self, name, lo, hi):
        self.name, self.lo, self.hi = name, lo, hi
        self.blocks = {}       # structure, placed first
        self.late = {}         # pistons, wiring and attachables, which need support
        self.power = []        # steps that bring the built mechanism to its resting state
        self.on, self.off = [], []          # steps
        self.on_state, self.off_state = {}, {}
        self.midway = {}       # "on"/"off": (index of the step to stop after, state there)
        self.extras = []       # (label, [(steps, state)]) checked once, from rest to rest
        self.also = {}         # cell: names a moving part can leave there
        self.moving = set()    # pistons that are themselves pushed

    def fill(self, x, y, z, block, into=None):
        into = self.blocks if into is None else into
        xs, ys, zs = (v if isinstance(v, range) else [v] for v in (x, y, z))
        for i in xs:
            for j in ys:
                for k in zs:
                    into[i, j, k] = block

    def cells(self):
        return {**self.blocks, **self.late}

    def marks(self):
        """Parts that never move, so their presence says the mechanism is here."""
        kinds = ("piston", "sticky_piston", "observer", "sculk_sensor")
        return {c: name(b) for c, b in self.late.items() if name(b) in kinds and c not in self.moving}

    def allowed(self):
        """Every block name the mechanism can have in each cell of its box."""
        names = {}

        def add(cell, block):
            found = names.setdefault(cell, set())
            found.add(name(block))
            found.update(TWINS.get(name(block), ()))

        for cell, block in [*self.blocks.items(), *self.late.items()]:
            add(cell, block)
        sequences = [self.power, self.on, self.off] + [s for _, pairs in self.extras for s, _ in pairs]
        for steps in sequences:
            for commands, _ in steps:
                for verb, cell, block in commands:
                    if verb == "setblock":
                        add(cell, block)
        states = [self.on_state, self.off_state] + [state for _, state in self.midway.values()]
        for state in states:
            for cell, block in state.items():
                add(cell, block)
        for cell, more in self.also.items():
            for block in more:
                add(cell, block)
        for (x, y, z), block in self.late.items():
            found = re.search(r'piston \["facing_direction"=(\d)\]', block)
            if found:
                dx, dy, dz = FACING[int(found[1])]
                arm = "sticky_piston_arm_collision" if block.startswith("sticky") else "piston_arm_collision"
                add((x + dx, y + dy, z + dz), arm)
        return names


def name(block):
    return block.split(" ")[0]


# the step along each facing_direction of a piston
FACING = {0: (0, -1, 0), 1: (0, 1, 0), 2: (0, 0, 1), 3: (0, 0, -1), 4: (1, 0, 0), 5: (-1, 0, 0)}
TWINS = {"unpowered_repeater": ("powered_repeater",), "redstone_torch": ("unlit_redstone_torch",)}


def put(cells, block):
    return [("setblock", c, block) for c in cells]


def gate():
    """2 wide x 4 high split gate; each leaf slides into its pier."""
    m = Mechanism("gate", (-4, 0, -2), (5, 6, 2))
    m.fill(range(-3, 5), 0, range(-1, 2), WALL)
    m.fill(range(-3, 5), range(1, 6), range(-1, 2), WALL)
    m.fill(range(0, 2), range(1, 5), range(-1, 2), AIR)
    rows = range(1, 5)
    for y in rows:
        m.blocks[-1, y, 0] = m.blocks[2, y, 0] = LEAF
        m.late[-2, y, 0], m.late[3, y, 0] = sticky(4), sticky(5)
    power = [(x, y, 0) for x in (-3, 4) for y in rows]
    for c in power:
        m.blocks[c] = WALL
    m.power = [(put(power, POWER), 1)]
    m.off = [(put(power, POWER), 1)]                          # shut
    m.on = [(put(power, WALL), 1)]                            # open
    door = [(x, y, 0) for x in (0, 1) for y in rows]
    pier = [(x, y, 0) for x in (-1, 2) for y in rows]
    m.off_state = {c: LEAF for c in door}
    m.on_state = {**{c: AIR for c in door}, **{c: LEAF for c in pier}}
    return m


def timed_door():
    """1x2 sliding door that shuts itself. A button (or pressure plate) starts a
    pulse that seven repeater taps hold up; a torch inverts it, so the pistons
    stay powered, and the door shut, whenever nothing is happening."""
    m = Mechanism("timed-door", (-3, 0, -4), (20, 4, 2))
    m.fill(range(-2, 20), 0, range(-3, 2), WALL)
    m.fill(range(-2, 5), range(1, 4), range(-1, 2), WALL)
    m.fill(0, range(1, 3), range(-1, 2), AIR)
    for y in (1, 2):
        m.blocks[1, y, 0] = TRIM                              # the plug, not yet pushed out
        m.blocks[0, y, 0] = AIR
        m.late[2, y, 0] = sticky(5)
    m.blocks[3, 1, 0] = AIR
    m.blocks[3, 2, 0] = WALL                                  # powered by the torch below it
    m.blocks[4, 1, 0] = WALL                                  # torch support
    m.blocks[5, 1, -2] = WALL                                 # button block
    taps = range(6, 19, 2)
    for x in taps:
        m.late[x, 1, -2] = "redstone_wire"
        m.late[x, 1, -1] = repeater("north")
    for x in taps[:-1]:
        m.late[x + 1, 1, -2] = repeater("west", 3)
    m.fill(range(6, 19), 1, 0, "redstone_wire", m.late)       # bus
    m.late[5, 1, 0] = repeater("east")
    m.late[4, 1, -2] = 'wooden_button ["facing_direction"=4]'
    torch = [("setblock", (3, 1, 0), 'redstone_torch ["torch_facing_direction"="east"]')]
    m.power = [(torch, 1)]
    # The console cannot press a button, so a redstone block stands in for the
    # powered button block for about as long as a wooden button stays down.
    m.on = [(put([(5, 1, -2)], POWER), 1.5)]
    m.off = [(put([(5, 1, -2)], WALL), 6)]
    m.on_state = {(0, 1, 0): AIR, (0, 2, 0): AIR, (1, 1, 0): TRIM, (1, 2, 0): TRIM}
    button = {(4, 1, -2): 'wooden_button ["facing_direction"=4]'}
    m.on_state.update(button)
    m.off_state = {(0, 1, 0): TRIM, (0, 2, 0): TRIM, **button}
    # An arrow in a wooden button holds it down until the arrow is gone, so this
    # is the one way to press the real button without a player.
    m.extras = [("button", [
        ([([("summon", (4.93, 2.5, -1.5), "arrow")], 2)], m.on_state),
        ([([("kill", (4.5, 1.5, -1.5), "arrow")], 7)], m.off_state),
    ])]
    return m


def dais():
    """2x2 boss dais: sunk in a pit, level with the floor, then raised. Two
    sticky pistons are stacked under each block and driven one after the other."""
    m = Mechanism("dais", (-3, 0, -3), (4, 7, 4))
    m.fill(range(-2, 4), range(0, 5), range(-2, 4), WALL)
    m.fill(range(0, 2), range(1, 6), range(0, 2), AIR)
    columns = [(x, z) for x in (0, 1) for z in (0, 1)]
    for x, z in columns:
        m.blocks[x, 3, z] = "gilded_blackstone"
        m.late[x, 1, z], m.late[x, 2, z] = sticky(1), sticky(1)
    below = [(x, 0, z) for x, z in columns]
    beside = {y: [(x, y, z) for x in (-1, 2) for z in (0, 1)] for y in (2, 3)}
    m.on = [(put(below, POWER), 1), (put(beside[3], POWER), 1)]
    m.off = [(put(beside[3], WALL), 1), (put(below, WALL), 1),
             # the lower piston only brought the upper one down; it reaches up
             # once into the gap to take hold of the dais again
             (put(beside[2], POWER), 1), (put(beside[2], WALL), 1)]
    flush = {**{(x, 4, z): "gilded_blackstone" for x, z in columns},
             **{(x, 5, z): AIR for x, z in columns}}
    m.midway = {"on": (0, flush), "off": (0, flush)}
    m.moving = {(x, 2, z) for x, z in columns}
    for x, z in columns:
        m.also[x, 3, z] = ["sticky_piston", "sticky_piston_arm_collision"]
        m.also[x, 4, z] = ["sticky_piston_arm_collision"]
    m.on_state = {(x, 5, z): "gilded_blackstone" for x, z in columns}
    m.off_state = {**{(x, 3, z): "gilded_blackstone" for x, z in columns},
                   **{(x, y, z): AIR for x, z in columns for y in (4, 5)}}
    return m


def stair():
    """Four steps that slide out of a flat wall."""
    m = Mechanism("stair", (-2, 0, -2), (5, 6, 5))
    m.fill(range(-1, 5), 0, range(-1, 4), WALL)
    m.fill(range(-1, 5), range(1, 6), range(1, 4), WALL)
    power = []
    for i in range(4):
        y = 1 + i
        m.blocks[i, y, 1] = "smooth_sandstone"
        m.late[i, y, 2] = sticky(3)
        power.append((i, y, 3))
    m.on = [(put([c], POWER), 0.4) for c in power]            # bottom step first
    m.off = [(put([c], WALL), 0.4) for c in reversed(power)]
    m.on_state = {(i, 1 + i, 0): "smooth_sandstone" for i in range(4)}
    m.off_state = {**{(i, 1 + i, 1): "smooth_sandstone" for i in range(4)},
                   **{(i, 1 + i, 0): AIR for i in range(4)}}
    return m


BULB = "waxed_copper_bulb"


def lights():
    """Five copper bulbs that light in turn, and go out in turn, each time the
    block an observer watches is changed."""
    m = Mechanism("lights", (-3, 0, -2), (12, 3, 4))
    m.fill(range(-2, 11), 0, range(-1, 3), WALL)
    m.blocks[-1, 1, 0] = WALL                                 # the watched cell
    m.late[0, 1, 0] = 'observer ["minecraft:facing_direction"="west"]'
    bulbs = []
    for i in range(5):
        x = 1 + 2 * i
        m.late[x, 1, 0] = "redstone_wire"
        if i < 4:
            m.late[x + 1, 1, 0] = repeater("west", 1)
        m.late[x, 1, 1] = repeater("north")
        m.blocks[x, 1, 2] = BULB
        bulbs.append((x, 1, 2))
    m.on = [(put([(-1, 1, 0)], "cobblestone"), 2)]
    m.off = [(put([(-1, 1, 0)], WALL), 2)]
    m.on_state = {c: BULB + ' ["lit"=true]' for c in bulbs}
    m.off_state = {c: BULB + ' ["lit"=false]' for c in bulbs}
    # The wipe is too quick to watch from the console. Its order is shown by
    # taking out one repeater at a time: only the bulbs before the gap answer.
    for k in range(1, 5):
        cut = (2 * k, 1, 0)
        part = {c: m.on_state[c] if i < k else m.off_state[c] for i, c in enumerate(bulbs)}
        m.extras.append((f"order-{k}", [
            ([([("setblock", cut, AIR)], 1)] + m.on, part),
            (m.off + [([("setblock", cut, m.late[cut])], 1)], m.off_state),
        ]))
    return m


def arm():
    """Boss intro trip: a sculk sensor fires a piston that knocks a redstone
    block one place along. Where the block sits is the memory, so the director
    reads it, and resets it, whenever it likes."""
    m = Mechanism("arm", (-2, 0, -3), (6, 3, 3))
    m.fill(range(-1, 6), 0, range(-2, 3), WALL)
    m.late[0, 1, 0] = "sculk_sensor"
    m.late[1, 1, 0] = "redstone_wire"
    m.late[2, 1, 0] = 'piston ["facing_direction"=4]'
    home, moved = (3, 1, 0), (4, 1, 0)
    m.blocks[home] = POWER
    reset = put([moved], AIR) + put([home], POWER)
    # placing the parts is itself a vibration, so the build ends by resetting
    m.power = [([], 4), (reset, 2)]
    # A console cannot walk, so a thrown snowball makes the vibration.
    m.on = [([("summon", (0, 3, 2), "snowball")], 3)]
    m.off = [(reset, 4)]
    # left like this, a walker sets nothing off
    m.disarm = [(put([moved], POWER) + put([home], AIR), 1)]
    m.on_state = {moved: POWER, home: AIR}
    m.off_state = {home: POWER, moved: AIR}
    return m


# the order is the walkthrough route, with the trip next to what it sets off
ALL = {f.__name__.replace("_", "-"): f for f in (timed_door, stair, gate, lights, dais, arm)}

# where each one stands relative to the build origin, along x
SPACING = 32


def offset(name):
    return list(ALL).index(name) * SPACING


def command(step, origin):
    verb, cell, block = step
    x, y, z = (a + b for a, b in zip(origin, cell))
    if verb == "summon":
        return f"summon {block} {x} {y} {z}"
    if verb == "kill":
        return f"kill @e[type={block},x={x},y={y},z={z},r=3]"
    return f"{verb} {x} {y} {z} {block}"


def build_commands(m, origin):
    """Commands that clear the mechanism's box and place it, unpowered."""
    ox, oy, oz = origin
    (x0, y0, z0), (x1, y1, z1) = m.lo, m.hi
    out = [f"fill {ox + x0} {oy + y0} {oz + z0} {ox + x1} {oy + y1} {oz + z1} air"]
    for group in (m.blocks, m.late):
        order = sorted(group, key=lambda c: (c[1], c[0], c[2]))
        out += [command(("setblock", c, group[c]), origin) for c in order if group[c] != AIR]
    return out
