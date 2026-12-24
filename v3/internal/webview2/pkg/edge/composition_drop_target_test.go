//go:build windows

package edge

import (
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/internal/webview2/internal/w32"
	"golang.org/x/sys/windows"
)

func TestCompositionDropTargetRegistration(t *testing.T) {
	lockWebView2Thread(t)
	hwnd := newLiveTestWindow(t)
	refs := 0
	drag := &ICoreWebView2CompositionController3{Vtbl: &ICoreWebView2CompositionController3Vtbl{}}
	drag.Vtbl.Release = NewComProc(func(uintptr) uintptr {
		refs--
		return uintptr(refs)
	})
	composition := &ICoreWebView2CompositionController{Vtbl: &ICoreWebView2CompositionControllerVtbl{}}
	composition.Vtbl.QueryInterface = NewComProc(func(_ uintptr, iid *GUID, result **ICoreWebView2CompositionController3) uintptr {
		if *iid != *NewGUID("{9570570E-4D76-4361-9EE1-F04D0DBDFB1E}") {
			return uintptr(windows.E_NOINTERFACE)
		}
		refs++
		*result = drag
		return 0
	})

	// Use real OLE registration on the same hidden HWND, including a failed
	// duplicate registration and a reference held past controller teardown.
	for range 10 {
		target, err := registerCompositionDropTarget(hwnd, nil, composition)
		if err != nil {
			t.Fatal(err)
		}
		e := &Chromium{dropTarget: target}
		if extra, err := registerCompositionDropTarget(hwnd, nil, composition); err == nil || extra != nil || refs != 1 {
			t.Fatalf("duplicate registration: target=%p err=%v refs=%d", extra, err, refs)
		}
		var held *compositionDropTarget
		for _, iid := range []*GUID{iidUnknown, iidDropTarget} {
			hr, _, _ := target.vtbl.QueryInterface.Call(uintptr(unsafe.Pointer(target)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&held)))
			if hr != 0 || held != target {
				t.Fatalf("QueryInterface: hr=%x held=%p", hr, held)
			}
			if iid == iidUnknown {
				held.vtbl.Release.Call(uintptr(unsafe.Pointer(held)))
			}
		}
		e.Close()
		e.Close()
		if refs != 0 || handlerRefCount(unsafe.Pointer(target)) != 1 || held.dragLeave() != uintptr(windows.E_FAIL) {
			t.Fatalf("after Close: controller refs=%d target refs=%d", refs, handlerRefCount(unsafe.Pointer(target)))
		}
		if n, _, _ := held.vtbl.Release.Call(uintptr(unsafe.Pointer(held))); n != 0 {
			t.Fatalf("target still has %d references", n)
		}
	}

	// S_FALSE would indicate a leaked OLE initialization on this thread.
	// Balance the probe itself on both success codes.
	hr, _, _ := w32.Ole32OleInitialize.Call(0)
	if int32(hr) >= 0 {
		w32.Ole32OleUninitialize.Call()
	}
	if hr != uintptr(windows.S_OK) {
		t.Fatalf("OleInitialize after teardown = 0x%08x, want S_OK", uint32(hr))
	}
}

func TestCompositionDropTargetForwarding(t *testing.T) {
	// Exercise both native call boundaries with the platform's POINTL layout.
	const splitPoint = unsafe.Sizeof(uintptr(0)) == 4
	lockWebView2Thread(t)
	hwnd := newLiveTestWindow(t)
	screen := POINT{X: 9, Y: 37}
	clientToScreen := windows.NewLazySystemDLL("user32.dll").NewProc("ClientToScreen")
	if ok, _, err := clientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&screen))); ok == 0 {
		t.Fatal(err)
	}
	controller := &ICoreWebView2Controller{vtbl: &_ICoreWebView2ControllerVtbl{
		GetBounds: NewComProc(func(_ uintptr, rect *Rect) uintptr {
			*rect = Rect{Left: 14, Top: 11}
			return 0
		}),
	}}
	drag := &ICoreWebView2CompositionController3{Vtbl: &ICoreWebView2CompositionController3Vtbl{}}
	target := &compositionDropTarget{vtbl: &compositionDropVtbl, hwnd: hwnd, view: dropView{controller, drag}}
	held := 0
	data := &IDataObject{IUnknown{Vtbl: &IUnknownVtbl{
		AddRef:  NewComProc(func(uintptr) uintptr { held++; return 1 }),
		Release: NewComProc(func(uintptr) uintptr { held--; return 1 }),
	}}}
	var calls string
	check := func(name string, keys uint32, point POINT, effect *uint32) uintptr {
		calls += name
		if keys != 9 || point != (POINT{-5, 26}) || *effect != 3 {
			t.Errorf("keys=%d point=%v effect=%d", keys, point, *effect)
		}
		*effect = 1
		return 0
	}
	withData := func(name string) ComProc {
		invoke := func(this uintptr, obj *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
			if obj != data {
				t.Error("wrong IDataObject")
			}
			return check(name, keys, point, effect)
		}
		if splitPoint {
			return NewComProc(func(this uintptr, obj *IDataObject, keys uint32, x, y int32, effect *uint32) uintptr {
				return invoke(this, obj, keys, POINT{x, y}, effect)
			})
		}
		return NewComProc(invoke)
	}
	drag.Vtbl.DragEnter = withData("enter ")
	if splitPoint {
		drag.Vtbl.DragOver = NewComProc(func(_ uintptr, keys uint32, x, y int32, effect *uint32) uintptr {
			return check("over ", keys, POINT{x, y}, effect)
		})
	} else {
		drag.Vtbl.DragOver = NewComProc(func(_ uintptr, keys uint32, point POINT, effect *uint32) uintptr {
			return check("over ", keys, point, effect)
		})
	}
	drag.Vtbl.DragLeave = NewComProc(func(uintptr) uintptr {
		calls += "leave "
		return uintptr(windows.E_FAIL)
	})
	drag.Vtbl.Drop = withData("drop")
	this := unsafe.Pointer(target)
	for _, method := range []ComProc{target.vtbl.DragEnter, target.vtbl.DragOver, target.vtbl.DragLeave, target.vtbl.DragEnter, target.vtbl.Drop} {
		effect := uint32(3)
		var hr uintptr
		switch method {
		case target.vtbl.DragLeave:
			hr, _, _ = method.Call(uintptr(this))
			if uint32(hr) != uint32(windows.E_FAIL) {
				t.Errorf("DragLeave HRESULT = %x", hr)
			}
			continue
		case target.vtbl.DragOver:
			if splitPoint {
				hr, _, _ = method.Call(uintptr(this), 9, uintptr(screen.X), uintptr(screen.Y), uintptr(unsafe.Pointer(&effect)))
			} else {
				hr, _, _ = method.Call(uintptr(this), 9, screen.uintptr(), uintptr(unsafe.Pointer(&effect)))
			}
		default:
			if splitPoint {
				hr, _, _ = method.Call(uintptr(this), uintptr(unsafe.Pointer(data)), 9, uintptr(screen.X), uintptr(screen.Y), uintptr(unsafe.Pointer(&effect)))
			} else {
				hr, _, _ = method.Call(uintptr(this), uintptr(unsafe.Pointer(data)), 9, screen.uintptr(), uintptr(unsafe.Pointer(&effect)))
			}
		}
		if hr != 0 || effect != 1 {
			t.Errorf("hr=%x effect=%d", hr, effect)
		}
	}
	if calls != "enter over leave enter drop" || held != 0 {
		t.Errorf("unexpected sequence %q, %d references to the data", calls, held)
	}
}
