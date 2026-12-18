package hub

import "testing"

func TestGetNameNoPanicOnNilInfoDuringFirstAnnouncement(t *testing.T) {
	h := &Hub{
		ID:  "abcdef1234567890abcdef1234567890", // >= 8 chars so getName() reaches the switch
		Map: "main",
		// Info intentionally nil: no Info exists while the first
		// announcement of a Hub is being checked.
	}
	var got string
	var panicked bool
	var panicVal interface{}
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				panicVal = r
			}
		}()
		got = h.StringWithoutLocking()
	}()
	if panicked {
		t.Fatalf("nil-pointer dereference in getName() with Info==nil: %v", panicVal)
	}
	if want := "<Hub 3456-7890>"; got != want {
		t.Fatalf("StringWithoutLocking() = %q, want %q", got, want)
	}
}
