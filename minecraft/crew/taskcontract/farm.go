package taskcontract

// Farm is the farm body. A and P are each side's area and position types. Crop
// is what to sow in farmland already empty, and may be left out. Till hoes the
// area's soil and plants Crop there, which it then has to name.
type Farm[A, P any] struct {
	Template string `json:"template"`
	Area     *A     `json:"area"`
	Chest    *P     `json:"chest"`
	Crop     string `json:"crop"`
	Till     bool   `json:"till"`
}

// FarmCrops are the crops a farm task may name.
var FarmCrops = []string{"wheat", "carrots", "potatoes", "beetroot"}

const farmArea = `{"template":"farm","area":{"min":{"x":0,"y":64,"z":0},"max":{"x":8,"y":64,"z":8}}`
const farm = farmArea + `,"chest":{"x":-2,"y":64,"z":-2}`

// FarmCases are run by both sides' tests.
var FarmCases = []Case{
	{"farm", farm + `}`, true},
	{"crop", farm + `,"crop":"beetroot"}`, true},
	{"empty crop", farm + `,"crop":""}`, true},
	{"widest area", `{"template":"farm","area":{"min":{"x":0,"y":64,"z":0},"max":{"x":63,"y":64,"z":63}},"chest":{"x":-2,"y":64,"z":-2}}`, true},
	{"till", farm + `,"crop":"wheat","till":true}`, true},
	{"till without a crop", farm + `,"till":true}`, false},
	{"till mistyped", farm + `,"crop":"wheat","till":"yes"}`, false},
	{"unknown crop", farm + `,"crop":"melon"}`, false},
	{"seed instead of crop", farm + `,"crop":"wheat_seeds"}`, false},
	{"crop mistyped", farm + `,"crop":1}`, false},
	{"no area", `{"template":"farm","chest":{"x":-2,"y":64,"z":-2}}`, false},
	{"half an area", `{"template":"farm","area":{"min":{"x":0,"y":64,"z":0}},"chest":{"x":-2,"y":64,"z":-2}}`, false},
	{"inverted area", `{"template":"farm","area":{"min":{"x":8,"y":64,"z":0},"max":{"x":0,"y":64,"z":8}},"chest":{"x":-2,"y":64,"z":-2}}`, false},
	{"wide area", `{"template":"farm","area":{"min":{"x":0,"y":64,"z":0},"max":{"x":64,"y":64,"z":8}},"chest":{"x":-2,"y":64,"z":-2}}`, false},
	{"area outside", `{"template":"farm","area":{"min":{"x":499,"y":64,"z":0},"max":{"x":500,"y":64,"z":8}},"chest":{"x":-2,"y":64,"z":-2}}`, false},
	{"no chest", farmArea + `}`, false},
	{"chest outside", farmArea + `,"chest":{"x":-2,"y":321,"z":-2}}`, false},
	{"extra field", farm + `,"qty":8}`, false},
}
