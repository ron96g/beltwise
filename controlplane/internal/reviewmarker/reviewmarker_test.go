package reviewmarker

import "testing"

func TestItem(t *testing.T) {
	for body, want := range map[string]string{
		"verdict\n\n" + Format("item-1", "abc"):        "item-1",
		"verdict\n\n" + Format("item-1", "abc") + "\n": "item-1",
		Format("item-1", "abc") + "\nmore text":        "",
		"quote: " + Format("item-1", "abc"):            "",
		"x\n" + Prefix + " item=item-1 -->":            "",
	} {
		got, ok := Item(body)
		if got != want || ok != (want != "") {
			t.Errorf("Item(%q) = %q, %v; want %q", body, got, ok, want)
		}
	}
}

func TestParse(t *testing.T) {
	m, ok := Parse("reply\n\n" + FormatReply("item-1", "abc", KindAddressed))
	if !ok || m != (Marker{Item: "item-1", Revision: "abc", Kind: KindAddressed}) {
		t.Fatalf("Parse = %+v, %v", m, ok)
	}
	m, ok = Parse("review\n" + Format("item-1", "abc"))
	if !ok || m != (Marker{Item: "item-1", Revision: "abc"}) {
		t.Fatalf("Parse = %+v, %v", m, ok)
	}
}
