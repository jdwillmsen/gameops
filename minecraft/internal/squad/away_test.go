package squad

import "testing"

func TestAUnitOutOfServiceHoldsNoPlace(t *testing.T) {
	st := NewStore()
	away := ""
	st.SetAway(func(u string) bool { return u == away })
	st.Hello(Hello{Unit: "a", Squad: "alpha", Role: roleVanguard})
	st.Hello(Hello{Unit: "b", Squad: "alpha", Role: roleStriker})
	if d, _ := st.Delta("alpha", 0); d.Leader.Unit != "a" {
		t.Fatalf("leader %s", d.Leader.Unit)
	}
	away = "a"
	d, _ := st.Delta("alpha", 0)
	if d.Leader.Unit != "b" || len(d.Members) != 1 {
		t.Fatalf("leader %s of %d", d.Leader.Unit, len(d.Members))
	}
	st.Hello(Hello{Unit: "a", Squad: "alpha", Role: roleVanguard})
	if st.Member("alpha", "a") {
		t.Fatal("rejoined while away")
	}
}
