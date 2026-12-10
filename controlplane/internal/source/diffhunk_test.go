package source

import (
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
)

const twoHunks = `@@ -10,4 +10,5 @@ func a() {
 ctx := 1
-old := 2
+new := 2
+added := 3
 tail := 4
@@ -40,2 +41,3 @@ func b() {
 keep()
+more()
 end()`

func TestParsePatchSides(t *testing.T) {
	d := ParsePatch(twoHunks)
	for _, l := range []int{10, 11, 12, 13, 41, 42, 43} {
		if !d.Commentable(forge.SideNew, 0, l) {
			t.Errorf("RIGHT %d should be commentable", l)
		}
	}
	for _, l := range []int{10, 11, 12, 40, 41} {
		if !d.Commentable(forge.SideOld, 0, l) {
			t.Errorf("LEFT %d should be commentable", l)
		}
	}
	for _, l := range []int{9, 14, 30, 44} {
		if d.Commentable("", 0, l) {
			t.Errorf("RIGHT %d is outside the diff", l)
		}
	}
	if d.Commentable(forge.SideOld, 0, 13) {
		t.Error("LEFT 13 is outside the old hunk")
	}
}

func TestCommentableRanges(t *testing.T) {
	d := ParsePatch(twoHunks)
	if !d.Commentable(forge.SideNew, 11, 13) {
		t.Error("a range inside one hunk is commentable")
	}
	if d.Commentable(forge.SideNew, 13, 41) {
		t.Error("a range spanning two hunks is rejected")
	}
	if d.Commentable(forge.SideNew, 13, 11) {
		t.Error("an inverted range is rejected")
	}
}

func TestParsePatchMalformed(t *testing.T) {
	if d := ParsePatch("not a patch\n+x"); len(d.New)+len(d.Old) != 0 {
		t.Fatalf("a malformed patch yields lines: %+v", d)
	}
}
