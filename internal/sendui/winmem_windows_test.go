//go:build windows

package sendui

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWinMemoryRoundTrip(t *testing.T) {
	in := minMaxInfo{MinTrackSize: winPoint{X: 760, Y: 630}}
	var out minMaxInfo
	addr := uintptr(unsafe.Pointer(&in))
	if !readWinMemory(addr, &out) {
		t.Fatal("readWinMemory could not read the process buffer")
	}
	if out.MinTrackSize != in.MinTrackSize {
		t.Fatalf("read value = %+v, want %+v", out.MinTrackSize, in.MinTrackSize)
	}
	out.MinTrackSize = winPoint{X: 800, Y: 640}
	if !writeWinMemory(addr, &out) {
		t.Fatal("writeWinMemory could not write the process buffer")
	}
	if in.MinTrackSize != (winPoint{X: 800, Y: 640}) {
		t.Fatalf("write value = %+v, want 800x640", in.MinTrackSize)
	}
}

func TestNativeDropTargetIdentityAndReferenceCount(t *testing.T) {
	dt := &winDropTarget{Refs: 1}
	if !dt.allocateCOMObject() {
		t.Fatal("allocateCOMObject failed")
	}
	object := dt.object
	defer func() {
		dropTargetsMu.Lock()
		delete(dropTargets, object)
		dropTargetsMu.Unlock()
		dt.freeCOMObject()
	}()
	dropTargetsMu.Lock()
	dropTargets[object] = dt
	dropTargetsMu.Unlock()

	runtime.GC()
	var first uintptr
	if !readWinMemory(object, &first) || first != dt.vtable {
		t.Fatalf("native object vtable = %#x, want %#x", first, dt.vtable)
	}
	for i, want := range dropVtbl {
		var got uintptr
		if !readWinMemory(dt.vtable+uintptr(i)*unsafe.Sizeof(uintptr(0)), &got) {
			t.Fatalf("could not read vtable slot %d", i)
		}
		if got != want {
			t.Fatalf("vtable slot %d = %#x, want %#x", i, got, want)
		}
	}

	iid := windows.GUID{Data1: 0x00000122, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	var gotObject uintptr
	if hr := dropQueryInterface(object, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&gotObject))); hr != 0 {
		t.Fatalf("QueryInterface(IDropTarget) returned %#x", hr)
	}
	if gotObject != object {
		t.Fatalf("QueryInterface returned %#x, want native object %#x", gotObject, object)
	}
	if got := dropAddRef(object); got != 3 {
		t.Fatalf("AddRef count = %d, want 3", got)
	}
	if got := dropRelease(object); got != 2 {
		t.Fatalf("Release count = %d, want 2", got)
	}
	if got := dropRelease(object); got != 1 {
		t.Fatalf("Release count = %d, want 1", got)
	}
	if got := dropRelease(object); got != 0 {
		t.Fatalf("final Release count = %d, want 0", got)
	}
	if dt.object != 0 || lookupDropTarget(object) != nil {
		t.Fatal("final release did not retire the native COM identity")
	}
}
