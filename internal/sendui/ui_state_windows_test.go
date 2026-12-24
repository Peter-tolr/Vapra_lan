//go:build windows

package sendui

import (
	"fmt"
	"strings"
	"testing"

	"vapralan/internal/sendpc"
)

func TestPackingStateTextAndOriginalNameAvailability(t *testing.T) {
	it := sendpc.Item{State: "packing", ArchiveProgress: 37, ArchiveBytes: 2048, OriginalName: "资料", Name: "资料.zip", Kind: "folder"}
	got, _ := itemStateText(it, false)
	if !strings.Contains(got, "打包中 37%") || !strings.Contains(got, "临时 ZIP 2.0 KiB") {
		t.Fatalf("packing text=%q", got)
	}
	it.ArchiveProgress = 0
	if got, _ := itemStateText(it, false); !strings.Contains(got, "正在压缩") {
		t.Fatalf("zero-progress text=%q", got)
	}
	snap := sendpc.Snapshot{Items: []sendpc.Item{it}}
	if !strings.Contains(fmt.Sprint(snap.Items[0].OriginalName), "资料") {
		t.Fatal("original folder name unavailable")
	}
}
