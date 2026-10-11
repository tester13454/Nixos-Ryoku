package ingress

import "testing"

func TestPoorAccountAlwaysAllowed(t *testing.T) {
	in := Input{Coins: 0, DeviceCount: 0, SeenDevice: false, SeenSubnet: false}
	if got := Evaluate(in); got != Allow {
		t.Fatalf("poor account on new hardware = %q, want allow", got)
	}
}

func TestRichUnseenUnseenQuarantined(t *testing.T) {
	in := Input{Coins: 20, DeviceCount: 1, SeenDevice: false, SeenSubnet: false}
	if got := Evaluate(in); got != Quarantine {
		t.Fatalf("rich handoff shape = %q, want quarantine", got)
	}
}

func TestKnownDeviceOrSubnetAllowed(t *testing.T) {
	for _, in := range []Input{
		{Coins: 20, DeviceCount: 1, SeenDevice: true, SeenSubnet: false},
		{Coins: 20, DeviceCount: 1, SeenDevice: false, SeenSubnet: true},
		{Coins: 15, DeviceCount: 3, SeenDevice: true, SeenSubnet: true},
	} {
		if got := Evaluate(in); got != Allow {
			t.Fatalf("known territory %+v = %q, want allow", in, got)
		}
	}
}

func TestOverCapRejectsBeforeHold(t *testing.T) {
	in := Input{Coins: 1000, DeviceCount: 4, SeenDevice: false, SeenSubnet: false}
	if got := Evaluate(in); got != RejectMaxDevices {
		t.Fatalf("over-cap roster = %q, want reject", got)
	}
}

func TestBlindnessFailsClosedOnlyForRich(t *testing.T) {
	if got := Evaluate(Input{Coins: 50, DeviceCount: -1}); got != Quarantine {
		t.Fatalf("blind rich login = %q, want quarantine", got)
	}
	if got := Evaluate(Input{Coins: 0, DeviceCount: -1}); got != Allow {
		t.Fatalf("blind poor login = %q, want allow", got)
	}
}

func TestThresholdBoundary(t *testing.T) {
	if got := Evaluate(Input{Coins: 14, DeviceCount: 0}); got != Allow {
		t.Fatalf("14 coins = %q, want allow", got)
	}
	if got := Evaluate(Input{Coins: 15, DeviceCount: 0}); got != Quarantine {
		t.Fatalf("15 coins unseen = %q, want quarantine", got)
	}
}
