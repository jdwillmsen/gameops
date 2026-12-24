"""Sitting pose solved from each skeleton, because one set of angles cannot seat six builds.

Animation space matches model space: +y up, -z forward. A negative x rotation swings a
point behind the pivot (+z) downwards, and a hanging leg forwards.
"""
import math

LEGS = ("back_left_leg", "back_right_leg")
TAIL_DROP = 20   # degrees below level the sitting tail aims for when it has room


def pitched(y: float, z: float, degrees: float) -> tuple:
    """(y, z) relative to a pivot, pitched nose-up by the given angle."""
    a = math.radians(degrees)
    return y * math.cos(a) - z * math.sin(a), y * math.sin(a) + z * math.cos(a)


def _bones(geometry: dict) -> dict:
    return {b["name"]: b for b in geometry["minecraft:geometry"][0]["bones"]}


def _lift(bones: dict, pitch: float) -> tuple:
    """(how far the body moves down, lowest body point) for a pitch.

    The body moves down only as far as keeps the belly resting on the front legs.
    """
    body = bones["body"]
    py, pz = body["pivot"][1], body["pivot"][2]
    front = bones["front_left_leg"]
    # The front face of the leg is where a rising chest would open a gap first.
    z = min(c["origin"][2] for c in front["cubes"])
    corners = [(c["origin"][1] + dy - py, c["origin"][2] + dz - pz) for c in body["cubes"]
               for dy in (0, c["size"][1]) for dz in (0, c["size"][2])]
    belly = min(c["origin"][1] for c in body["cubes"]
                if c["origin"][2] <= z + 0.5 < c["origin"][2] + c["size"][2]) - py
    drop = front["pivot"][1] - 0.5 - (py + pitched(belly, z - pz, pitch)[0])
    return drop, py + drop + min(pitched(y, z, pitch)[0] for y, z in corners)


def pitch_for(geometry: dict) -> float:
    """The body pitch that puts the hindquarters on the ground."""
    bones = _bones(geometry)
    low, high = 0.0, 60.0
    for _ in range(40):
        mid = (low + high) / 2
        low, high = (mid, high) if _lift(bones, mid)[1] > 0 else (low, mid)
    return round((low + high) / 2, 1)


def sit(geometry: dict) -> dict:
    bones = _bones(geometry)
    pitch = pitch_for(geometry)
    drop, _ = _lift(bones, pitch)
    pivot = bones["body"]["pivot"]

    def placed(name):
        p = bones[name]["pivot"]
        y, z = pitched(p[1] - pivot[1], p[2] - pivot[2], pitch)
        return pivot[1] + drop + y, pivot[2] + z

    out = {
        "body": {"rotation": [-pitch, 0, 0], "position": [0, round(drop, 2), 0]},
        "head": {"rotation": [pitch, 0, 0]},
    }
    a = math.radians(pitch)
    for name in LEGS:
        leg = bones[name]
        width = leg["cubes"][0]["size"][0]
        # Haunches lie flat on the ground beside the belly, not inside it. The offset is
        # turned back into the pitched body's frame, which the leg's position is read in.
        up = width / 2 - placed(name)[0]
        side = math.copysign(width / 2, leg["pivot"][0])
        out[name] = {"rotation": [round(pitch - 90, 1), 0, 0],
                     "position": [round(side, 2), round(up * math.cos(a), 2), round(-up * math.sin(a), 2)]}
    tail = bones["tail"]
    cube = tail["cubes"][0]
    room = (placed("tail")[0] - cube["size"][1] / 2) / cube["size"][2]
    drop_angle = min(TAIL_DROP, math.degrees(math.asin(max(-1.0, min(1.0, room)))))
    droop = -tail.get("rotation", [0, 0, 0])[0]
    out["tail"] = {"rotation": [round(pitch + droop - drop_angle, 1), 0, 0]}
    return out
