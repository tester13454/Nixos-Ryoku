package enforcement

import "testing"

func TestSwitchboard(t *testing.T) {
	b := NewSwitchboard()
	if b.Mode(ModeObserve) != ModeObserve || b.DryRun(true) != true {
		t.Fatal("empty board must follow config")
	}
	if b.ModeSet() || b.DryRunSet() {
		t.Fatal("empty board must report no overrides")
	}
	m := ModeEnforce
	b.SetMode(&m)
	d := true
	b.SetDryRun(&d)
	if b.Mode(ModeObserve) != ModeEnforce || b.DryRun(false) != true {
		t.Fatal("overrides must win")
	}
	if !b.ModeSet() || !b.DryRunSet() {
		t.Fatal("must report overrides live")
	}
	b.SetMode(nil)
	b.SetDryRun(nil)
	if b.Mode(ModeObserve) != ModeObserve || b.DryRun(true) != true {
		t.Fatal("cleared board must follow config")
	}
	var nilBoard *Switchboard
	if nilBoard.Mode(ModeEnforce) != ModeEnforce || nilBoard.DryRun(false) != false {
		t.Fatal("nil board must follow config")
	}
}
