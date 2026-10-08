package api

import "testing"

func TestAgeSelfReportHit(t *testing.T) {
	hit := []string{
		"i'm 12",
		"I am 15",
		"im 9",
		"I'm a minor",
		"i am a MINOR",
		"born in 2012",
		"Born in 2009",
		"  im   17  ",
	}
	for _, s := range hit {
		if !ageSelfReportHit(s) {
			t.Errorf("missed self-report %q", s)
		}
	}
	miss := []string{
		"Aldric the Brave",
		"Nova Starfarer",
		"i have 12 cats",
		"minor issue with login",
		"player2",
		"born in 1990",
		"12345",
		"",
		"ambient music enjoyer",
	}
	for _, s := range miss {
		if ageSelfReportHit(s) {
			t.Errorf("false positive on %q", s)
		}
	}
}
