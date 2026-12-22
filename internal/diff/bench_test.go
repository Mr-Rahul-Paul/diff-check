package diff_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

func gitCmd(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = isolatedGitEnv()
	return cmd
}

// changedRepo has n edited files (every tenth of them renamed) with about perFile changed lines each.
func changedRepo(b *testing.B, n, perFile int) string {
	files := map[string]string{}
	body := func(i int, word string) string {
		var s strings.Builder
		for l := 0; l < perFile*2; l++ {
			w := "return"
			if l%4 == 0 {
				w = word
			}
			fmt.Fprintf(&s, "\t\tif value%d := %s(ctx, item%d, %d); value%d != nil {\n", l, w, i, l, l)
		}
		return s.String()
	}
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("pkg%d/file%d.go", i%40, i)] = body(i, "loadOld")
	}
	dir := startFeat(b, files)
	for i := 0; i < n; i++ {
		p := fmt.Sprintf("pkg%d/file%d.go", i%40, i)
		if i%10 == 0 {
			os.Remove(filepath.Join(dir, p))
			p = fmt.Sprintf("pkg%d/moved%d.go", i%40, i)
		}
		putFile(b, dir, p, body(i, "loadNew"))
	}
	gitTB(b, dir, "add", "-A")
	return dir
}

func benchDiff(b *testing.B, dir string) {
	req := request(b, dir, diff.ScopeAll)
	var idx, pat float64
	for b.Loop() {
		start := b.Elapsed()
		res, err := diff.Compute(context.Background(), req)
		if err != nil {
			b.Fatal(err)
		}
		mid := b.Elapsed()
		if err := diff.LoadPatches(context.Background(), res, res.Files, 4, false); err != nil {
			b.Fatal(err)
		}
		idx += float64((mid - start).Milliseconds())
		pat += float64((b.Elapsed() - mid).Milliseconds())
	}
	b.ReportMetric(idx/float64(b.N), "index-ms")
	b.ReportMetric(pat/float64(b.N), "patches-ms")
}

func BenchmarkDiff50Files5000Lines(b *testing.B) { benchDiff(b, changedRepo(b, 50, 100)) }
func BenchmarkDiff2000Files(b *testing.B)        { benchDiff(b, changedRepo(b, 2000, 8)) }

func BenchmarkDiff2000Untracked(b *testing.B) {
	dir := startFeat(b, map[string]string{"gone": "gone\n"})
	os.Remove(filepath.Join(dir, "gone"))
	for i := 0; i < 2000; i++ {
		putFile(b, dir, fmt.Sprintf("d%d/f%d", i%50, i), numbered(fmt.Sprint(i), 100))
	}
	benchDiff(b, dir)
}

func BenchmarkDiff500Binaries(b *testing.B) {
	files := map[string]string{}
	for i := 0; i < 500; i++ {
		files[fmt.Sprint("img", i)] = fmt.Sprint(i, "\x00")
	}
	dir := startFeat(b, files)
	for p, c := range files {
		putFile(b, dir, p, c+"more")
	}
	gitTB(b, dir, "commit", "-qam", "c")
	benchDiff(b, dir)
}

func BenchmarkDiffDirNamedB(b *testing.B) {
	files := map[string]string{}
	for i := 0; i < 300; i++ {
		files[fmt.Sprintf("plan b/f%d", i)] = "a\n"
	}
	dir := startFeat(b, files)
	for p := range files {
		putFile(b, dir, p, "b\n")
	}
	benchDiff(b, dir)
}

func BenchmarkWordDiff(b *testing.B) {
	o := "\t\tif value := loadOld(ctx, item, request.Header.Get(\"X-Name\")); value != nil && len(value.items) > 0 {"
	n := "\t\tif result := loadNew(ctx, items, request.Header.Get(\"X-Other\")); result != nil || len(result.items) > 1 {"
	b.ReportAllocs()
	for b.Loop() {
		diff.ComputeWordDiff(o, n, 4)
	}
}
