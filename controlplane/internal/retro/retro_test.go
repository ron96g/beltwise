package retro

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	if Window("x\nwindow: 14d\n") != 14*24*time.Hour || Window("none") != DefaultWindow || Window("window: 0d") != DefaultWindow {
		t.Fatal("window parsing")
	}
}

func TestVerdict(t *testing.T) {
	for _, c := range []struct {
		base, target, cur float64
		n                 int
		want              string
	}{
		{1, 0.5, 0.5, 5, Improved}, {1, 0.1, 0.85, 5, Improved}, {1, 0.1, 0.95, 5, NoChange}, {1, 0.1, 1.2, 5, Regressed},
		{0, 0, 0.1, 5, Regressed}, {0, 0, 0, 5, NoChange}, {1, 0, 0, 4, InsufficientData},
	} {
		if got := Verdict(c.base, c.target, Value{c.cur, c.n}, 5); got != c.want {
			t.Fatalf("%+v = %s", c, got)
		}
	}
}
