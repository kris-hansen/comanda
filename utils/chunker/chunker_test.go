package chunker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitFileRejectsOverlapNotSmallerThanSize(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.txt")
	var sb strings.Builder
	for i := 0; i < 20; i++ {
		sb.WriteString("word1 word2 word3\n")
	}
	if err := os.WriteFile(input, []byte(sb.String()), 0644); err != nil {
		t.Fatal(err)
	}

	for _, by := range []string{"lines", "bytes", "tokens"} {
		for _, overlap := range []int{5, 8} { // equal to and greater than size
			cfg := ChunkConfig{By: by, Size: 5, Overlap: overlap}
			t.Run(by+"/overlap_"+string(rune('0'+overlap)), func(t *testing.T) {
				var res *ChunkResult
				var err error
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Fatalf("SplitFile panicked: %v", r)
						}
					}()
					res, err = SplitFile(input, cfg)
				}()
				if err == nil {
					_ = CleanupChunks(res)
					t.Fatalf("expected an error for overlap %d >= size %d, got %d chunks", cfg.Overlap, cfg.Size, res.TotalChunks)
				}
			})
		}
	}
}

func TestSplitFileOverlapSmallerThanSize(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.txt")
	if err := os.WriteFile(input, []byte("a\nb\nc\nd\ne\nf\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := SplitFile(input, ChunkConfig{By: "lines", Size: 3, Overlap: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer CleanupChunks(res)

	want := []string{"a\nb\nc", "c\nd\ne", "e\nf"}
	if res.TotalChunks != len(want) {
		t.Fatalf("got %d chunks, want %d", res.TotalChunks, len(want))
	}
	for i, p := range res.ChunkPaths {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want[i] {
			t.Errorf("chunk %d = %q, want %q", i, got, want[i])
		}
	}
}
