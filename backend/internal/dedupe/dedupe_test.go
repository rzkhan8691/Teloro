package dedupe

import "testing"

func TestTracker(t *testing.T) {
	tr := NewTracker()
	if !tr.MarkIfNew("a", 1) || tr.MarkIfNew("a", 1) {
		t.Fatal("first insert must be new, repeat must be duplicate")
	}
	tr.MarkIfNew("a", 3)
	if w := tr.Watermark("a"); w != 1 {
		t.Fatalf("watermark %d, want 1 (gap at 2)", w)
	}
	if tr.MarkIfNew("a", 3) {
		t.Fatal("out-of-order duplicate not detected")
	}
	tr.MarkIfNew("a", 2)
	if w := tr.Watermark("a"); w != 3 {
		t.Fatalf("watermark %d, want 3 after gap filled", w)
	}
	if !tr.MarkIfNew("b", 1) {
		t.Fatal("devices must be independent")
	}
}
