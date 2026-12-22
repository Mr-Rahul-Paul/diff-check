package diff

import "testing"

func FuzzParsePatch(f *testing.F) {
	f.Add([]byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n line1\n-line2\n+line2new\n+line3\n\\ No newline at end of file\n"))
	f.Add([]byte("diff --git \"a/foo\\nbar\" \"b/foo\\nbar\"\nrename from a\nrename to b\n"))
	f.Add([]byte("@@ -0,0 +1 @@\n+x\n"))
	f.Add([]byte("diff --git a/ b/\n@@ -abc +def @@\n+\n-\n \n\\\n"))
	f.Add([]byte(""))
	f.Add([]byte{0x00, 0xff, 0xfe, 'a'})

	f.Fuzz(func(t *testing.T, data []byte) {
		_ = ParsePatches(data)
		_, _ = ParseRawAndNumstat(data)
	})
}

func TestWordDiffRules(t *testing.T) {
	// Normal changed identifier pair highlights changed word.
	oldSp, newSp := ComputeWordDiff("    return call(q)", "    return invoke(q)", 4)
	if len(oldSp) == 0 || len(newSp) == 0 {
		t.Fatalf("expected word diff spans, got %v / %v", oldSp, newSp)
	}

	// Over 500 chars skipped.
	longA := string(make([]byte, 510))
	longB := longA + "x"
	if o, n := ComputeWordDiff(longA, longB, 4); o != nil || n != nil {
		t.Fatalf("expected nil spans for >500 char lines")
	}

	// Less than 30% matching skipped.
	if o, n := ComputeWordDiff("completely unrelated alpha beta gamma", "12345 67890 !@#$% ^&*()", 4); o != nil || n != nil {
		t.Fatalf("expected nil spans when <30%% matches, got %v / %v", o, n)
	}

	// Tab expansion to 4 columns.
	if got := ExpandTabs("\tx", 4); got != "    x" {
		t.Fatalf("ExpandTabs got %q", got)
	}
}
