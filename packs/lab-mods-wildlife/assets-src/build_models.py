import bear_rig
import cat_rig
import hyena_rig
import sit_pose
from species import Species

# Every rig keeps the cat bone names, so one walk, idle and attack serve all species; the sit
# pose depends on the build, so each species has its own.
# One list for the animation file, the client entity files and their tests.
ANIMATION_NAMES = ("walk", "sit", "idle", "attack")
ANIMATION_PREFIX = "animation.gameops.cat."

SWING = "math.cos(query.modified_distance_moved * 24.0) * {amp} * query.modified_move_speed"
LUNGE = "math.sin(variable.attack_time * 180.0)"


RIGS = {"cat": cat_rig, "bear": bear_rig, "hyena": hyena_rig}


def rig_layout(s: Species) -> list:
    rig = RIGS[s.rig]
    return rig.layout(rig.PARAMS[s.id])


def geometry(s: Species) -> dict:
    rig = RIGS[s.rig]
    return rig.build(rig.PARAMS[s.id], f"geometry.gameops.{s.id}")


def animation_id(s: Species, name: str) -> str:
    return ANIMATION_PREFIX + (f"sit_{s.id}" if name == "sit" else name)


def animations(species: list) -> dict:
    bones = {
        "walk": {
            "front_left_leg": {"rotation": [SWING.format(amp="40.0"), 0, 0]},
            "back_right_leg": {"rotation": [SWING.format(amp="40.0"), 0, 0]},
            "front_right_leg": {"rotation": [SWING.format(amp="-40.0"), 0, 0]},
            "back_left_leg": {"rotation": [SWING.format(amp="-40.0"), 0, 0]},
            "tail": {"rotation": [0, "math.cos(query.modified_distance_moved * 12.0) * 8.0", 0]},
        },
        "idle": {
            "tail": {"rotation": [0, "math.sin(query.life_time * 120.0) * 14.0", 0]},
            "head": {"rotation": ["math.clamp(query.target_x_rotation, -30.0, 30.0)",
                                  "math.clamp(query.target_y_rotation, -60.0, 60.0)", 0]},
        },
        "attack": {
            # The head stays on its neck: it only dips, and the whole body carries the lunge.
            "body": {"position": [0, 0, f"-1.0 * {LUNGE}"]},
            "head": {"rotation": [f"20.0 * {LUNGE}", 0, 0]},
        },
    }
    out = {animation_id(None, n): bones[n] for n in ANIMATION_NAMES if n != "sit"}
    out.update({animation_id(s, "sit"): sit_pose.sit(geometry(s)) for s in species})
    return {
        "format_version": "1.8.0",
        "animations": {n: {"loop": True, "bones": b} for n, b in out.items()},
    }
