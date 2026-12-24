//go:build windows

package sendui

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// This file implements a tiny COM IDropTarget in pure Go. WM_DROPFILES only
// arrives after a drop, so a classic DragAcceptFiles window cannot highlight
// the drop zone while the pointer is still dragging. RegisterDragDrop gives us
// DragEnter/DragOver/DragLeave without adding any dependency.
var (
	ole32             = windows.NewLazySystemDLL("ole32.dll")
	pOleInitialize    = ole32.NewProc("OleInitialize")
	pOleUninitialize  = ole32.NewProc("OleUninitialize")
	pRegisterDragDrop = ole32.NewProc("RegisterDragDrop")
	pRevokeDragDrop   = ole32.NewProc("RevokeDragDrop")
	pReleaseStgMedium = ole32.NewProc("ReleaseStgMedium")
)

const (
	cfHDrop      = 15
	dvAspectData = 1
	tymedHGlobal = 1
)

type formatETC struct {
	CFORMAT    uint16
	PTargetDev uintptr
	Aspect     uint32
	Index      int32
	Tymed      uint32
}

type stgMedium struct {
	Tymed          uint32
	_pad           uint32
	Union          uintptr
	PUnkForRelease uintptr
}

type winDropTarget struct {
	// object and vtable are addresses of LocalAlloc blocks, never Go pointers.
	// OLE receives only object as its this pointer; callbacks resolve this
	// through dropTargets to recover the Go state.
	object uintptr
	vtable uintptr
	Hwnd   uintptr
	UI     *sendUI
	Refs   int32
}

var dropVtbl = [7]uintptr{
	syscall.NewCallback(dropQueryInterface),
	syscall.NewCallback(dropAddRef),
	syscall.NewCallback(dropRelease),
	syscall.NewCallback(dropDragEnter),
	syscall.NewCallback(dropDragOver),
	syscall.NewCallback(dropDragLeave),
	syscall.NewCallback(dropDrop),
}

var (
	dropTargetsMu sync.Mutex
	dropTargets   = make(map[uintptr]*winDropTarget)
)

func lookupDropTarget(this uintptr) *winDropTarget {
	dropTargetsMu.Lock()
	dt := dropTargets[this]
	dropTargetsMu.Unlock()
	return dt
}

// allocateCOMObject puts only the vtable address in native memory. The Go
// object stays in dropTargets; no Go pointer is stored in Win32 memory.
func (dt *winDropTarget) allocateCOMObject() bool {
	slot := unsafe.Sizeof(uintptr(0))
	vtable, err := windows.LocalAlloc(windows.LPTR, uint32(slot)*uint32(len(dropVtbl)))
	if err != nil || vtable == 0 {
		return false
	}
	for i := range dropVtbl {
		fn := dropVtbl[i]
		if !writeWinMemory(vtable+uintptr(i)*slot, &fn) {
			_, _ = windows.LocalFree(windows.Handle(vtable))
			return false
		}
	}
	object, err := windows.LocalAlloc(windows.LPTR, uint32(slot))
	if err != nil || object == 0 {
		_, _ = windows.LocalFree(windows.Handle(vtable))
		return false
	}
	if !writeWinMemory(object, &vtable) {
		_, _ = windows.LocalFree(windows.Handle(object))
		_, _ = windows.LocalFree(windows.Handle(vtable))
		return false
	}
	dt.object = object
	dt.vtable = vtable
	return true
}

func (dt *winDropTarget) freeCOMObject() {
	if dt == nil {
		return
	}
	if dt.object != 0 {
		_, _ = windows.LocalFree(windows.Handle(dt.object))
		dt.object = 0
	}
	if dt.vtable != 0 {
		_, _ = windows.LocalFree(windows.Handle(dt.vtable))
		dt.vtable = 0
	}
}

func (u *sendUI) installDropTarget(hwnd uintptr) {
	if u == nil || hwnd == 0 || u.drop != nil {
		return
	}
	hr := call(pOleInitialize, 0)
	if hr == 0 || hr == 1 {
		u.oleInitialized = true
	}
	dt := &winDropTarget{Hwnd: hwnd, UI: u, Refs: 1}
	if !dt.allocateCOMObject() {
		if u.oleInitialized {
			call(pOleUninitialize)
			u.oleInitialized = false
		}
		return
	}
	dropTargetsMu.Lock()
	dropTargets[dt.object] = dt
	dropTargetsMu.Unlock()
	u.drop = dt
	if call(pRegisterDragDrop, hwnd, dt.object) == 0 {
		u.dropRegistered = true
		return
	}
	u.drop = nil
	dropRelease(dt.object)
	if u.oleInitialized {
		call(pOleUninitialize)
		u.oleInitialized = false
	}
}

func (u *sendUI) revokeDropTarget() {
	if u == nil {
		return
	}
	if u.dropRegistered && u.hwnd != 0 {
		_ = call(pRevokeDragDrop, u.hwnd)
		u.dropRegistered = false
	}
	if dt := u.drop; dt != nil {
		u.drop = nil
		dropRelease(dt.object)
	}
	if u.oleInitialized {
		call(pOleUninitialize)
		u.oleInitialized = false
	}
}

func dropQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return 0x80004003 // E_POINTER
	}
	if riid == 0 {
		return 0x80004003
	}
	var iid windows.GUID
	if !readWinMemory(riid, &iid) {
		return 0x80004003
	}
	unknown := windows.GUID{Data1: 0, Data2: 0, Data3: 0, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	idt := windows.GUID{Data1: 0x00000122, Data2: 0, Data3: 0, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	if iid != unknown && iid != idt {
		return 0x80004002 // E_NOINTERFACE
	}
	if !writeWinMemory(ppv, &this) {
		return 0x80004003
	}
	dropAddRef(this)
	return 0
}

func dropAddRef(this uintptr) uintptr {
	dropTargetsMu.Lock()
	defer dropTargetsMu.Unlock()
	dt := dropTargets[this]
	if dt == nil {
		return 0
	}
	dt.Refs++
	return uintptr(dt.Refs)
}

func dropRelease(this uintptr) uintptr {
	dropTargetsMu.Lock()
	dt := dropTargets[this]
	if dt == nil {
		dropTargetsMu.Unlock()
		return 0
	}
	if dt.Refs > 0 {
		dt.Refs--
	}
	refs := dt.Refs
	var retire *winDropTarget
	if refs == 0 {
		delete(dropTargets, this)
		retire = dt
	}
	dropTargetsMu.Unlock()
	if retire != nil {
		retire.freeCOMObject()
	}
	return uintptr(refs)
}

func dropSetEffect(effect uintptr, allowedOnlyCopy bool) {
	if effect == 0 {
		return
	}
	var allowed uint32
	if !readWinMemory(effect, &allowed) {
		return
	}
	if allowed&1 != 0 {
		if allowed != 1 {
			var value uint32 = 1 // DROPEFFECT_COPY
			_ = writeWinMemory(effect, &value)
		}
	} else if !allowedOnlyCopy {
		if allowed != 0 {
			var value uint32
			_ = writeWinMemory(effect, &value)
		}
	}
}

func dropMarkDragging(this uintptr, active bool) {
	dt := lookupDropTarget(this)
	if dt == nil || dt.UI == nil {
		return
	}
	if dt.UI.dragActive != active {
		dt.UI.dragActive = active
		dt.UI.invalidate()
	}
}

func dropDragEnter(this, dataObj, keyState, pt, effect uintptr) uintptr {
	_ = dataObj
	_ = keyState
	_ = pt
	dropSetEffect(effect, false)
	dropMarkDragging(this, true)
	return 0
}

func dropDragOver(this, dataObj, keyState, pt, effect uintptr) uintptr {
	_ = this
	_ = dataObj
	_ = keyState
	_ = pt
	dropSetEffect(effect, false)
	return 0
}

func dropDragLeave(this uintptr) uintptr {
	dropMarkDragging(this, false)
	return 0
}

func dropDrop(this, dataObj, keyState, pt, effect uintptr) uintptr {
	_ = keyState
	_ = pt
	dropMarkDragging(this, false)
	paths := pathsFromDataObject(dataObj)
	if len(paths) == 0 {
		dropSetEffect(effect, false)
		return 0
	}
	dt := lookupDropTarget(this)
	if dt == nil || dt.UI == nil || dt.UI.srv == nil {
		return 0
	}
	dt.UI.srv.EnqueuePaths(paths)
	dt.UI.notice = "已加入发送队列"
	dt.UI.invalidate()
	_ = effect
	return 0
}

func comVtableCall(obj uintptr, index int, args ...uintptr) uintptr {
	if obj == 0 || index < 0 {
		return 0x80004003
	}
	var vtbl uintptr
	if !readWinMemory(obj, &vtbl) || vtbl == 0 {
		return 0x80004003
	}
	var fn uintptr
	if !readWinMemory(vtbl+uintptr(index)*unsafe.Sizeof(uintptr(0)), &fn) || fn == 0 {
		return 0x80004003
	}
	r0, _, _ := syscall.SyscallN(fn, args...)
	return r0
}

func hdropFormat() formatETC {
	return formatETC{CFORMAT: cfHDrop, Aspect: dvAspectData, Index: -1, Tymed: tymedHGlobal}
}

// pathsFromDataObject extracts CF_HDROP using only the IDataObject vtable and
// releases the STGMEDIUM. It never trusts the dropped text or name as a path.
func pathsFromDataObject(dataObj uintptr) []string {
	if dataObj == 0 {
		return nil
	}
	fmt := hdropFormat()
	var medium stgMedium
	hr := comVtableCall(dataObj, 3, dataObj, uintptr(unsafe.Pointer(&fmt)), uintptr(unsafe.Pointer(&medium)))
	if hr != 0 || medium.Union == 0 {
		return nil
	}
	defer call(pReleaseStgMedium, uintptr(unsafe.Pointer(&medium)))
	count := int(call(pDragQueryFileW, medium.Union, 0xFFFFFFFF, 0, 0))
	if count <= 0 {
		return nil
	}
	paths := make([]string, 0, count)
	buf := make([]uint16, 32768)
	for i := 0; i < count; i++ {
		n := call(pDragQueryFileW, medium.Union, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 && int(n) < len(buf) {
			paths = append(paths, windows.UTF16ToString(buf[:n]))
		}
	}
	runtime.KeepAlive(fmt)
	runtime.KeepAlive(medium)
	return paths
}
