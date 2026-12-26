package task

import "testing"

// The body crew-control queues to empty a draining unit.
func TestParseReturnInventory(t *testing.T) {
	tpl, err := ParseTemplate([]byte(`{"template":"return_inventory","chests":[{"x":1,"y":-60,"z":2},{"x":1,"y":-60,"z":3}]}`))
	if err != nil || len(tpl.Chests) != 2 {
		t.Fatalf("%+v, %v", tpl, err)
	}
	if skills, err := Expand(tpl, nil, nil); err != nil || len(skills) != 1 || skills[0].Name() != "return_inventory" {
		t.Fatalf("skills = %v, %v", skills, err)
	}
	for name, body := range map[string]string{
		"no chests":     `{"template":"return_inventory"}`,
		"empty row":     `{"template":"return_inventory","chests":[]}`,
		"twice":         `{"template":"return_inventory","chests":[{"x":1,"y":2,"z":3},{"x":1,"y":2,"z":3}]}`,
		"outside":       `{"template":"return_inventory","chests":[{"x":100000,"y":2,"z":3}]}`,
		"unknown field": `{"template":"return_inventory","chest":{"x":1,"y":2,"z":3}}`,
	} {
		if _, err := ParseTemplate([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if code := ReasonCode("return incomplete: no standing spot within reach of the chest"); code != ReasonReturnIncomplete {
		t.Errorf("reason code %q", code)
	}
}
