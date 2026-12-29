package task

import (
	"errors"
	"regexp"
	"strings"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

// The closed set of failure reasons. A reason string carries numbers (a status,
// a break count) and wording that changes between releases, so anything that
// groups or chains failures keys on the code instead. Adding a code is a
// change here and in the docs catalogue; consumers treat an unknown one as
// other.
const (
	ReasonMissingTool       = "missing_tool"
	ReasonKitChunkNotLoaded = "kit_chunk_not_loaded"
	ReasonKitNoPath         = "kit_no_path"
	ReasonKitChestTimeout   = "kit_chest_timeout"
	ReasonKitVisitTimeout   = "kit_visit_timeout"
	ReasonSessionLost       = "session_lost"
	ReasonDepositRejected   = "deposit_rejected"
	ReasonNoPickup          = "no_pickup"
	ReasonInventoryFull     = "inventory_full"
	ReasonChestFull         = "chest_full"
	ReasonNoReachableTarget = "no_reachable_target"
	ReasonTrapClimbFailed   = "trap_climb_failed"
	ReasonInventoryDesync   = "inventory_desync"
	ReasonChunkNotLoaded    = "chunk_not_loaded"
	ReasonNoPath            = "no_path"
	ReasonPlacementFailed   = "placement_failed"
	ReasonNoProgress        = "no_progress"
	ReasonUnitDied          = "unit_died"
	ReasonUnsafeNearby      = "unsafe_nearby"
	ReasonDimensionChanged  = "dimension_changed"
	// ReasonMovementCorrected is never the reason of a failed task: it is the
	// code crew-control puts on its rubberbanding event, listed here because
	// the catalogue is one closed set on both sides.
	ReasonMovementCorrected = "movement_corrected"
	ReasonOther             = "other"
)

// The codes of a unit's lifecycle, which crew-control puts on a transition.
// A unit sends the few that describe its own failure to come into service.
const (
	ReasonDeclared            = "declared"
	ReasonPodUnreachable      = "pod_unreachable"
	ReasonTokenRejected       = "token_rejected"
	ReasonWorldMismatch       = "world_mismatch"
	ReasonDeclarationMismatch = "declaration_mismatch"
	ReasonAuthFailed          = "auth_failed"
	ReasonProtocolMismatch    = "protocol_mismatch"
	ReasonSpawnTimeout        = "spawn_timeout"
	ReasonJoinFailed          = "join_failed"
	ReasonNameCollision       = "name_collision"
	ReasonHeartbeatLost       = "heartbeat_lost"
	ReasonOperatorDrain       = "operator_drain"
	ReasonDeclaredRetire      = "declared_retire"
	ReasonDrainTimeout        = "drain_timeout"
	ReasonUnitDraining        = "unit_draining"
	ReasonReturnIncomplete    = "return_incomplete"
	ReasonReleaseIncomplete   = "release_incomplete"
	ReasonRetired             = "retired"
	ReasonRetry               = "retry"
)

// ReasonCodes lists every code, for the docs test and for consumers that
// validate what a unit sent.
var ReasonCodes = []string{
	ReasonMissingTool, ReasonKitChunkNotLoaded, ReasonKitNoPath, ReasonKitChestTimeout,
	ReasonKitVisitTimeout, ReasonSessionLost, ReasonDepositRejected, ReasonNoPickup,
	ReasonNoReachableTarget, ReasonTrapClimbFailed, ReasonInventoryDesync,
	ReasonChunkNotLoaded, ReasonNoPath, ReasonPlacementFailed, ReasonNoProgress,
	ReasonUnitDied, ReasonUnsafeNearby, ReasonDimensionChanged, ReasonMovementCorrected, ReasonOther,
	ReasonInventoryFull, ReasonChestFull,
	ReasonDeclared, ReasonPodUnreachable, ReasonTokenRejected, ReasonWorldMismatch,
	ReasonDeclarationMismatch, ReasonAuthFailed, ReasonProtocolMismatch, ReasonSpawnTimeout,
	ReasonJoinFailed, ReasonNameCollision, ReasonHeartbeatLost, ReasonOperatorDrain,
	ReasonDeclaredRetire, ReasonDrainTimeout, ReasonUnitDraining, ReasonReturnIncomplete,
	ReasonReleaseIncomplete, ReasonRetired, ReasonRetry,
}

// reasonRule is one row of the mapping. Rows are tried in order and the first
// match wins, so the specific phrase must precede the general one it contains.
type reasonRule struct {
	match *regexp.Regexp
	code  string
}

// Patterns tolerate embedded numbers (status 6, after 3 breaks) because the
// skills format them into the string.
var reasonRules = []reasonRule{
	// First: what kept the items goes on to say why.
	{regexp.MustCompile(`^return incomplete`), ReasonReturnIncomplete},
	// These end whatever else the message says, which is what caused it.
	{regexp.MustCompile(`inventory is full$`), ReasonInventoryFull},
	{regexp.MustCompile(`chest is full$`), ReasonChestFull},
	{regexp.MustCompile(`^no [a-z_ ]+ in inventory$|^not enough blocks to shelter`), ReasonMissingTool},
	{regexp.MustCompile(`^the shelter was breached$`), ReasonUnsafeNearby},
	{regexp.MustCompile(`trapped with no walking path|climbing out of a trap|still no path after climbing|no way down from the pillar`), ReasonTrapClimbFailed},
	{regexp.MustCompile(`no pickup after \d+ breaks|^no pickup for \d+ cut [a-z_]+, left behind$`), ReasonNoPickup},
	{regexp.MustCompile(`server rejected the (deposit|withdrawal|source stack)`), ReasonDepositRejected},
	{regexp.MustCompile(`inventory did not show`), ReasonInventoryDesync},
	{regexp.MustCompile(`wire down|session ended|connection (lost|closed)`), ReasonSessionLost},
	{regexp.MustCompile(`no standing spot|cannot reach|the entrance is outside|the plan reaches outside|^no reachable .+ (in the area|within \d+ blocks)$|^target not found$|^no [a-z_]+ found in search area$|^no bed at the target$|^no furnace at the target$`), ReasonNoReachableTarget},
	{regexp.MustCompile(`no solid neighbour to place against|did not place the block|the target is not air or replaceable|the target is out of reach|blocks that cannot be broken`), ReasonPlacementFailed},
	{regexp.MustCompile(`^unit died$`), ReasonUnitDied},
	{regexp.MustCompile(`^the unit changed dimension$`), ReasonDimensionChanged},
	{regexp.MustCompile(`^a (hostile mob|player who is not crew) is nearby$`), ReasonUnsafeNearby},
	{regexp.MustCompile(`block did not break|^no progress after \d+ replans$|jump did not land|the server did not set the respawn point|never settled on the ground|unit did not come down|drifted off the pillar|^the furnace made no [a-z_]+$|^the dive found \d+ of \d+ [a-z_]+$|^cleanup stalled`), ReasonNoProgress},
	{regexp.MustCompile(`(chest|furnace) did not open within \d+ ticks`), ReasonKitChestTimeout},
	{regexp.MustCompile(`chunk is not loaded`), ReasonChunkNotLoaded},
	{regexp.MustCompile(`\bno path\b|no walking path`), ReasonNoPath},
}

// ReasonCode maps a failure reason to its closed code. Typed errors are
// matched by the skill that raised them before this is reached; this is the
// single place that classifies the free text the rest produce.
func ReasonCode(reason string) string {
	r := strings.ToLower(strings.TrimSpace(reason))
	if r == "" {
		return ""
	}
	for _, rule := range reasonRules {
		if rule.match.MatchString(r) {
			return rule.code
		}
	}
	return ReasonOther
}

// KitReasonCode classifies a failed kit visit. The same text means something
// else here than in a task: a chest that will not open or a path that does not
// exist is a kit problem the unit retries, not a failed piece of work.
func KitReasonCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, skill.ErrChestChunkNotLoaded):
		return ReasonKitChunkNotLoaded
	case errors.Is(err, skill.ErrChestNotOpened):
		return ReasonKitChestTimeout
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "visit took too long"):
		return ReasonKitVisitTimeout
	case strings.Contains(text, "chunk is not loaded"):
		return ReasonKitChunkNotLoaded
	case strings.Contains(text, "did not open within"):
		return ReasonKitChestTimeout
	case strings.Contains(text, "no path"), strings.Contains(text, "no standing spot"):
		return ReasonKitNoPath
	}
	return ReasonCode(text)
}
