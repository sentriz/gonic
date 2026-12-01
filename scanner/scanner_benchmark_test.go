package scanner_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"go.senan.xyz/gonic/mockfs"
)

func BenchmarkScanIncremental(b *testing.B) {
	m := mockfs.New(b)
	for i := range 5 {
		m.AddItemsPrefix(fmt.Sprintf("t-%d", i))
	}
	m.ScanAndClean()

	for b.Loop() {
		m.ScanAndClean()
	}
}

func BenchmarkScanFull(b *testing.B) {
	for b.Loop() {
		b.StopTimer()
		m := mockfs.New(b)
		for i := range 5 {
			m.AddItemsPrefix(fmt.Sprintf("t-%d", i))
		}
		b.StartTimer()
		m.ScanAndClean()
	}
}

func BenchmarkScanIncrementalManyAlbums(b *testing.B) {
	m := mockfs.New(b)
	for i := range 1000 {
		path := filepath.Join("artist", fmt.Sprintf("album-%04d", i), "track.flac")
		m.SetTrack(path, func(info *mockfs.TagInfo) {})
	}
	m.ScanAndClean()

	for b.Loop() {
		m.ScanAndClean()
	}
}
