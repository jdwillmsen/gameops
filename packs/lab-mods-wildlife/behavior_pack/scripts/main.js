import { world, system, ScriptEventSource, EffectTypes, ItemStack } from "@minecraft/server";
import {
  sprintPhase, pruneStale, auraDue, auraRecipients, auraAmplifier, nightOnly,
  packStrengthAmplifier, packSize, formatCensus, formatEffects, CENSUS_SPECIES,
  formatEvent, levelAllows, eventDue, litterSize, pickParent, PARENT_RANGE, LITTERS, tamedOwner,
} from "./abilities.js";
import { armorAction, itemOfTier } from "./armor.js";
import { ARMOR_PROPERTY } from "./armor_tiers.js";

// "off" | "info" | "debug". info logs one line per taming, sit, stand, burst, ability and hit, and an
// aura at most every AURA_LOG_TICKS per animal; debug logs every aura application. Edit and release to change it.
const LOG_LEVEL = "info";
const AURA_LOG_TICKS = 600;
const HIT_LOG_TICKS = 10;
const MAX_LOG_KEYS = 2000;

let auraLogState = new Map();
let hitLogState = new Map();

function logEvent(level, ev, fields) {
  if (!levelAllows(LOG_LEVEL, level)) return;
  try {
    console.warn(formatEvent(ev, fields, system.currentTick));
  } catch {
    // Logging must never stop the behaviour it describes.
  }
}

function ownerOf(entity) {
  try {
    return entity.getDynamicProperty("gameops:owner") ?? null;
  } catch {
    return null;
  }
}

const SPRINT = {
  "gameops:cheetah": { activeTicks: 160, tiredTicks: 160 },
  "gameops:tiger": { activeTicks: 60, tiredTicks: 200 },
};
// Only tamed, standing animals run their aura; recipients are chosen in abilities.js.
const AURAS = {
  "gameops:lion": {
    interval: 600, range: 16, effect: "strength", amplifier: 0, duration: 200, targets: ["owner", "pets"],
  },
  "gameops:black_leopard": {
    interval: 40, range: 0, effect: "strength", amplifier: 0, duration: 100, targets: ["self"], when: nightOnly,
  },
  "gameops:brown_bear": {
    interval: 20, range: 6, effect: "resistance", amplifier: 0, duration: 60, targets: ["owner"],
  },
  "gameops:hyena": {
    interval: 40, range: 0, effect: "strength", amplifier: (ctx) => packStrengthAmplifier(ctx.packSize),
    duration: 100, targets: ["self"], pack: { family: "gameops_hyena", range: 8 },
  },
};
// An unknown effect id only throws inside addEffect, where failures are swallowed; surface it once at load.
// Deferred because BDS rejects native calls such as EffectTypes.get during early execution and aborts the whole script.
system.run(() => {
  for (const [type, spec] of Object.entries(AURAS)) {
    if (!EffectTypes.get(spec.effect)) console.warn(`gameops:aura unknown effect ${spec.effect} for ${type}`);
  }
});
// Lets a headless smoke test tell "script never loaded" from "script loaded, nothing to do".
console.warn("gameops:wildlife script loaded");
const VARIANTS = {
  "gameops:tiger": ["orange", "white"], "gameops:lion": ["male", "female"], "gameops:hyena": ["regular", "alpha"],
};
const SITTING_PROPERTY = "gameops:sitting";
// The owner is saved on the entity when taming happens because the tameable component is removed with the wild group.
const OWNER_PROPERTY = "gameops:owner";
const DIMENSIONS = ["overworld", "nether", "the_end"];
const STEP = 5;
const TAME_SEARCH_RADIUS = 64;

const STATE_GRACE_TICKS = 6000;

let sprintState = new Map();
// Ids of burst animals that landed a hit since the last scan; collected here so the scan stays the only writer of sprintState.
let hitters = new Set();

world.afterEvents.entityHitEntity.subscribe((event) => {
  const attacker = event.damagingEntity;
  if (attacker.isValid && SPRINT[attacker.typeId]) hitters.add(attacker.id);
  logHit(attacker, event.hitEntity, "attacker");
  logHit(event.hitEntity, attacker, "victim");
});

function logHit(animal, other, role) {
  try {
    if (!animal.isValid || !animal.typeId.startsWith("gameops:") || !animal.hasComponent("minecraft:health")) return;
    if (!levelAllows(LOG_LEVEL, "info")) return;
    if (hitLogState.size > MAX_LOG_KEYS) hitLogState = new Map();
    if (!eventDue(hitLogState, `${animal.id}:${role}:${other.id}`, system.currentTick, HIT_LOG_TICKS).due) return;
    logEvent("info", "hit", {
      type: animal.typeId, id: animal.id, owner: ownerOf(animal), role,
      other_type: other.typeId, other_id: other.id,
    });
  } catch {
    // An entity that unloaded between the hit and this callback has nothing to log.
  }
}
let auraState = new Map();

function setPhase(entity, phase) {
  try {
    entity.triggerEvent(`gameops:ability_${phase}`);
  } catch {
    // An entity without the event must not stop the others.
  }
}

system.runInterval(() => {
  const tick = system.currentTick;
  const triggers = hitters;
  hitters = new Set();
  for (const dimId of DIMENSIONS) {
    for (const [type, cfg] of Object.entries(SPRINT)) {
      for (const entity of world.getDimension(dimId).getEntities({ type })) {
        if (!entity.isValid) continue;
        const prev = sprintState.get(entity.id);
        const next = sprintPhase(prev ?? { phase: "ready", until: 0 }, tick, cfg, triggers.has(entity.id));
        sprintState.set(entity.id, { ...next, lastSeen: tick });
        if (!prev || next.phase !== prev.phase) {
          setPhase(entity, next.phase);
          logPhase(entity, prev?.phase, next.phase);
        }
      }
    }
  }
  sprintState = pruneStale(sprintState, tick, STATE_GRACE_TICKS);
}, STEP);

function logPhase(entity, from, to) {
  try {
    emitPhase(entity, from, to);
  } catch {
    // The scan that changes the phase must survive a failed log line.
  }
}

function emitPhase(entity, from, to) {
  const base = { type: entity.typeId, id: entity.id, owner: ownerOf(entity) };
  const ability = entity.typeId === "gameops:tiger" ? "charge" : "sprint";
  if (to === "active") logEvent("info", "burst", { ...base, ability, phase: "start" });
  else if (to === "tired") logEvent("info", "burst", { ...base, ability, phase: "end" });
  else if (from) logEvent("info", "ability", { ...base, ability, phase: "ready" });
}

function isTamed(entity) {
  return entity.hasComponent("minecraft:is_tamed");
}

// minecraft:tameable only exists in the wild group, so a tamed animal answers undefined to it; the
// is_tamed marker is in the tamed group, which every pet tamed before the owner was stored also has.
// Such an older pet has no stored owner, so only its self and pet auras work until it is tamed again.
function wildlifeData(entity) {
  return {
    id: entity.id,
    pos: entity.location,
    owner: entity.getDynamicProperty(OWNER_PROPERTY),
    tamed: isTamed(entity),
    sitting: entity.getProperty(SITTING_PROPERTY) === true,
    type: "wildlife",
    ref: entity,
  };
}

// A burst of hearts and a chime so the player can see the taming worked. Cosmetic: a failure here must
// never undo the taming, so every call is guarded on its own.
function celebrateTaming(entity) {
  const { x, y, z } = entity.location;
  const top = y + (entity.getComponent("minecraft:collision_box")?.height ?? 1) + 0.3;
  for (let i = 0; i < 6; i++) {
    try {
      entity.dimension.spawnParticle("minecraft:heart_particle", {
        x: x + (Math.random() - 0.5) * 1.2, y: top + Math.random() * 0.4, z: z + (Math.random() - 0.5) * 1.2,
      });
    } catch {
      break;
    }
  }
  try {
    entity.dimension.playSound("random.levelup", entity.location, { volume: 0.7, pitch: 1.3 });
  } catch {
    // No sound is not a problem.
  }
}

// Last player to use an item on each wild animal, by animal id.
let feeds = new Map();

world.beforeEvents.playerInteractWithEntity.subscribe((event) => {
  const animal = event.target;
  if (!animal.typeId.startsWith("gameops:") || !event.itemStack || isTamed(animal)) return;
  if (feeds.size > MAX_LOG_KEYS) feeds = new Map();
  feeds.set(animal.id, { playerId: event.player.id, tick: system.currentTick });
});

// tamedToPlayerId answers during the tame event only for script taming, not for feeding.
world.afterEvents.dataDrivenEntityTrigger.subscribe((event) => {
  try {
    const native = event.entity.getComponent("minecraft:tameable")?.tamedToPlayerId;
    const ownerId = tamedOwner(native, feeds.get(event.entity.id), system.currentTick);
    feeds.delete(event.entity.id);
    if (ownerId) event.entity.setDynamicProperty(OWNER_PROPERTY, ownerId);
    logEvent("info", "tamed", { type: event.entity.typeId, id: event.entity.id, owner: ownerId });
    celebrateTaming(event.entity);
  } catch {
    // An entity that unloaded between the event and this callback has nothing to record.
  }
}, { eventTypes: ["gameops:on_tamed"] });

function isBaby(entity) {
  return entity.hasComponent("minecraft:is_baby");
}

function breedingData(entity) {
  return { ...wildlifeData(entity), type: entity.typeId, baby: isBaby(entity) };
}

function ownerPlayer(ownerId) {
  return world.getAllPlayers().find((p) => p.id === ownerId);
}

// Tames through the tameable component, the only way to give a cub the same native owner as its parent.
function tameCub(cub, player) {
  try {
    if (cub.isValid && cub.getComponent("minecraft:tameable")) cub.getComponent("minecraft:tameable").tame(player);
  } catch {
    // A cub that unloaded before the next tick stays wild; its parents can still be fed to try again.
  }
}

function variantOf(entity) {
  return entity.getComponent("minecraft:variant")?.value;
}

// Only species with variants define the event; a missing one throws and is ignored.
function inheritVariant(cub, value) {
  if (value === undefined || !VARIANTS[cub.typeId]) return;
  try {
    cub.triggerEvent(`gameops:set_variant_${VARIANTS[cub.typeId][value]}`);
  } catch {
    // The cub keeps the variant it rolled at birth.
  }
}

// The game spawns one cub per breeding; the rest of the litter is added here as extra cubs beside it.
// Deferred a tick because the newborn's groups are not applied when the trigger fires.
world.afterEvents.dataDrivenEntityTrigger.subscribe((event) => {
  const cub = event.entity;
  if (!LITTERS[cub.typeId]) return;
  system.run(() => {
    try {
      if (!cub.isValid) return;
      const parent = pickParent(breedingData(cub), cub.dimension
        .getEntities({ location: cub.location, maxDistance: PARENT_RANGE, type: cub.typeId }).map(breedingData));
      const player = parent && ownerPlayer(parent.owner);
      if (!parent || !player) {
        cub.triggerEvent("gameops:on_orphan");
        logEvent("info", "born", { type: cub.typeId, id: cub.id, owner: null, litter: 1 });
        return;
      }
      const variant = variantOf(parent.ref);
      const size = litterSize(cub.typeId, Math.random());
      inheritVariant(cub, variant);
      tameCub(cub, player);
      for (let i = 1; i < size; i++) {
        const extra = cub.dimension.spawnEntity(cub.typeId, cub.location);
        extra.triggerEvent("gameops:as_baby");
        inheritVariant(extra, variant);
        system.run(() => tameCub(extra, player));
      }
      logEvent("info", "born", { type: cub.typeId, id: cub.id, owner: parent.owner, litter: size });
    } catch {
      // A failed birth hook must not affect the cub that already exists.
    }
  });
}, { eventTypes: ["minecraft:entity_born"] });

// A cub is a third of the adult's health; without this the grown animal keeps the cub's current health.
world.afterEvents.dataDrivenEntityTrigger.subscribe((event) => {
  const animal = event.entity;
  system.run(() => {
    try {
      if (animal.isValid) animal.getComponent("minecraft:health")?.resetToMaxValue();
    } catch {
      // An animal that unloaded has nothing to heal.
    }
  });
}, { eventTypes: ["gameops:grow_up"] });

for (const [eventId, ev] of [["gameops:on_sit", "sit"], ["gameops:on_stand", "stand"]]) {
  world.afterEvents.dataDrivenEntityTrigger.subscribe((event) => {
    try {
      logEvent("info", ev, { type: event.entity.typeId, id: event.entity.id, owner: ownerOf(event.entity) });
    } catch {
      // An entity that unloaded between the event and this callback has nothing to log.
    }
  }, { eventTypes: [eventId] });
}

function nearbyWildlife(source, range, family = "gameops_wildlife") {
  return source.dimension
    .getEntities({ location: source.location, maxDistance: range, families: [family] })
    .map(wildlifeData);
}

function nearbyData(source, range) {
  const players = source.dimension.getPlayers({ location: source.location, maxDistance: range })
    .map((p) => ({ id: p.id, pos: p.location, type: "player", ref: p }));
  return [...players, ...nearbyWildlife(source, range)];
}

function logAura(entity, data, spec, amplifier, recipients) {
  try {
    emitAura(entity, data, spec, amplifier, recipients);
  } catch {
    // An aura must still be applied when its log line fails.
  }
}

function emitAura(entity, data, spec, amplifier, recipients) {
  if (!levelAllows(LOG_LEVEL, "info")) return;
  if (!levelAllows(LOG_LEVEL, "debug")) {
    if (auraLogState.size > MAX_LOG_KEYS) auraLogState = new Map();
    if (!eventDue(auraLogState, entity.id, system.currentTick, AURA_LOG_TICKS).due) return;
  }
  logEvent("info", "aura", {
    type: entity.typeId, id: entity.id, owner: data.owner ?? null, effect: spec.effect, amplifier,
    duration: spec.duration, kinds: spec.targets, targets: recipients.map((r) => r.id),
  });
}

function applyAura(entity, spec) {
  const ctx = { timeOfDay: world.getTimeOfDay(), tick: system.currentTick };
  const data = wildlifeData(entity);
  if (!data.tamed || data.sitting) return;
  const prev = auraState.get(entity.id) ?? { nextAt: 0 };
  const { due, next } = auraDue(prev, ctx.tick, spec, ctx);
  auraState.set(entity.id, { ...next, lastSeen: ctx.tick });
  if (!due) return;
  if (spec.pack) ctx.packSize = packSize(data, nearbyWildlife(entity, spec.pack.range, spec.pack.family), spec.pack.range);
  const amplifier = auraAmplifier(spec, ctx);
  if (amplifier == null) return;
  const candidates = spec.range > 0 ? nearbyData(entity, spec.range) : [];
  const options = { amplifier, showParticles: false };
  const recipients = auraRecipients(data, candidates, spec);
  logAura(entity, data, spec, amplifier, recipients);
  for (const r of recipients) {
    try {
      r.ref.addEffect(spec.effect, spec.duration, options);
    } catch {
      // A recipient that unloaded mid-scan must not stop the others.
    }
  }
}

system.runInterval(() => {
  for (const dimId of DIMENSIONS) {
    for (const [type, spec] of Object.entries(AURAS)) {
      for (const entity of world.getDimension(dimId).getEntities({ type })) {
        try {
          if (entity.isValid) applyAura(entity, spec);
        } catch {
          // An entity invalidated mid-scan must not stop the others.
        }
      }
    }
  }
  auraState = pruneStale(auraState, system.currentTick, STATE_GRACE_TICKS);
}, STEP);

function tameNearest(player) {
  // Filtered before ranking so unrelated entities cannot crowd the animal out of a fixed-size result.
  const candidates = player.dimension.getEntities({
    location: player.location,
    maxDistance: TAME_SEARCH_RADIUS,
    families: ["gameops_wildlife"],
  });
  const distance = (e) => {
    const l = e.location;
    const p = player.location;
    return (l.x - p.x) ** 2 + (l.y - p.y) ** 2 + (l.z - p.z) ** 2;
  };
  candidates.sort((a, b) => distance(a) - distance(b));
  for (const entity of candidates) {
    if (isTamed(entity)) continue;
    const tameable = entity.getComponent("minecraft:tameable");
    if (!tameable) continue;
    return tameable.tame(player);
  }
  return false;
}

system.afterEvents.scriptEventReceive.subscribe((event) => {
  if (event.id === "gameops:tame") {
    if (event.sourceType !== ScriptEventSource.Entity || event.sourceEntity?.typeId !== "minecraft:player") return;
    event.sourceEntity.sendMessage(tameNearest(event.sourceEntity) ? "Tamed." : "No wildlife nearby to tame.");
  } else if (event.id === "gameops:census") {
    const counts = {};
    for (const dimId of DIMENSIONS) {
      for (const species of CENSUS_SPECIES) {
        const type = `gameops:${species}`;
        counts[type] = (counts[type] ?? 0) + world.getDimension(dimId).getEntities({ type }).length;
      }
    }
    console.warn(formatCensus(counts));
  } else if (event.id === "gameops:effects") {
    const player = world.getPlayers({ name: event.message.trim() })[0];
    const amplifiers = {};
    for (const id of ["strength", "resistance"]) {
      const effect = player?.getEffect(id);
      if (effect) amplifiers[id] = effect.amplifier;
    }
    console.warn(formatEffects(event.message.trim(), amplifiers));
  } else if (event.id === "gameops:perf") {
    const start = system.currentTick;
    const t0 = Date.now();
    system.runTimeout(() => {
      const ticks = system.currentTick - start;
      console.warn(`gameops:perf mean_tick_ms=${((Date.now() - t0) / ticks).toFixed(2)} ticks=${ticks}`);
    }, 200);
  }
}, { namespaces: ["gameops"] });

// Armor is worn through a property and data-driven groups (see assets-src/armor.py); script only decides who
// may change it and moves the item. The before-event cannot write, so the change runs a tick later.
function setArmor(entity, tier) {
  entity.triggerEvent(`gameops:armor_${tier}`);
}

function applyArmorAction(player, animal, action) {
  if (!animal.isValid || !player.isValid) return;
  if (action.kind === "deny") {
    player.sendMessage(action.reason);
    return;
  }
  if (action.kind === "equip") {
    const slot = player.getComponent("minecraft:inventory")?.container?.getSlot(player.selectedSlotIndex);
    // The hand may have changed in the tick since the click.
    if (!slot?.hasItem() || slot.typeId !== action.item) return;
    if (slot.amount > 1) slot.amount -= 1;
    else slot.setItem(undefined);
    setArmor(animal, action.tier);
    animal.dimension.playSound(action.sound, animal.location);
    logEvent("info", "armor", { type: animal.typeId, id: animal.id, owner: ownerOf(animal), tier: action.tier, change: "equip" });
    return;
  }
  const item = itemOfTier(action.tier);
  setArmor(animal, 0);
  if (item) {
    const left = player.getComponent("minecraft:inventory")?.container?.addItem(new ItemStack(item, 1));
    if (left) animal.dimension.spawnItem(left, animal.location);
  }
  logEvent("info", "armor", { type: animal.typeId, id: animal.id, owner: ownerOf(animal), tier: action.tier, change: "remove" });
}

world.beforeEvents.playerInteractWithEntity.subscribe((event) => {
  const animal = event.target;
  if (!animal.typeId.startsWith("gameops:") || animal.getProperty(ARMOR_PROPERTY) === undefined) return;
  const player = event.player;
  const action = armorAction({
    tamed: isTamed(animal),
    ownerId: ownerOf(animal),
    playerId: player.id,
    sneaking: player.isSneaking,
    heldItem: event.itemStack?.typeId,
    current: animal.getProperty(ARMOR_PROPERTY),
  });
  if (action.kind === "ignore") return;
  event.cancel = true;
  system.run(() => {
    try {
      applyArmorAction(player, animal, action);
    } catch {
      // An animal or player that unloaded in the tick between the click and now has nothing to change.
    }
  });
});
