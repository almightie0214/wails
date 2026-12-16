//go:build windows

package edge

import (
	"errors"
	"fmt"
	"log"
	"unsafe"

	"github.com/wailsapp/wails/v3/internal/webview2/internal/w32"
	"golang.org/x/sys/windows"
)

// IDropTarget puts DragOver before DragLeave, unlike the WebView2 interface.
type dropTargetVtbl struct {
	_IUnknownVtbl
	DragEnter ComProc
	DragOver  ComProc
	DragLeave ComProc
	Drop      ComProc
}

type compositionDropTarget struct {
	vtbl       *dropTargetVtbl
	hwnd       uintptr
	controller *ICoreWebView2Controller // Borrowed until revoke.
	drag       *ICoreWebView2CompositionController3
}

var (
	iidDropTarget       = NewGUID("{00000122-0000-0000-C000-000000000046}")
	iidUnknown          = NewGUID("{00000000-0000-0000-C000-000000000046}")
	compositionDropVtbl = newDropTargetVtbl()
)

func newDropTargetVtbl() dropTargetVtbl {
	v := dropTargetVtbl{
		_IUnknownVtbl: _IUnknownVtbl{
			QueryInterface: NewComProc((*compositionDropTarget).queryInterface),
			AddRef:         NewComProc(handlerAddRef),
			Release:        NewComProc(handlerRelease),
		},
		DragLeave: NewComProc((*compositionDropTarget).dragLeave),
	}
	// POINTL is passed by value. On 32-bit Windows it spans two stack slots
	// and NewCallback only accepts arguments up to one word each.
	if unsafe.Sizeof(uintptr(0)) == 4 {
		v.DragEnter = NewComProc(func(t *compositionDropTarget, data *IDataObject, keys uint32, x, y int32, effect *uint32) uintptr {
			return t.dragEnter(data, keys, POINT{x, y}, effect)
		})
		v.DragOver = NewComProc(func(t *compositionDropTarget, keys uint32, x, y int32, effect *uint32) uintptr {
			return t.dragOver(keys, POINT{x, y}, effect)
		})
		v.Drop = NewComProc(func(t *compositionDropTarget, data *IDataObject, keys uint32, x, y int32, effect *uint32) uintptr {
			return t.drop(data, keys, POINT{x, y}, effect)
		})
	} else {
		v.DragEnter = NewComProc((*compositionDropTarget).dragEnter)
		v.DragOver = NewComProc((*compositionDropTarget).dragOver)
		v.Drop = NewComProc((*compositionDropTarget).drop)
	}
	return v
}

func (t *compositionDropTarget) queryInterface(iid *GUID, out **compositionDropTarget) uintptr {
	if out == nil {
		return uintptr(windows.E_POINTER)
	}
	*out = nil
	if iid == nil || (*iid != *iidDropTarget && *iid != *iidUnknown) {
		return uintptr(windows.E_NOINTERFACE)
	}
	handlerAddRef(unsafe.Pointer(t))
	*out = t
	return 0
}

// Register and revoke on the window's UI thread. CoInitializeEx alone does
// not enable OLE drag and drop. Even S_FALSE needs a matching OleUninitialize.
func registerCompositionDropTarget(hwnd uintptr, controller *ICoreWebView2Controller, composition *ICoreWebView2CompositionController) (*compositionDropTarget, error) {
	drag := composition.GetICoreWebView2CompositionController3()
	if drag == nil {
		return nil, errors.New("ICoreWebView2CompositionController3 unavailable")
	}
	hr, _, _ := w32.Ole32OleInitialize.Call(0)
	if int32(hr) < 0 {
		drag.Release()
		return nil, fmt.Errorf("OleInitialize failed: 0x%08x", uint32(hr))
	}
	t := &compositionDropTarget{vtbl: &compositionDropVtbl, hwnd: hwnd, controller: controller, drag: drag}
	// RegisterDragDrop takes its own reference, tracked by handlerAddRef.
	hr, _, _ = w32.Ole32RegisterDragDrop.Call(hwnd, uintptr(unsafe.Pointer(t)))
	if int32(hr) < 0 {
		drag.Release()
		w32.Ole32OleUninitialize.Call()
		return nil, fmt.Errorf("RegisterDragDrop failed: 0x%08x", uint32(hr))
	}
	return t, nil
}

func (t *compositionDropTarget) revoke() {
	// OLE can still hold an in-flight reference after the window closes.
	drag := t.drag
	t.drag = nil
	t.controller = nil
	hr, _, _ := w32.Ole32RevokeDragDrop.Call(t.hwnd)
	if int32(hr) < 0 {
		log.Printf("[WebView2] RevokeDragDrop failed: 0x%08x", uint32(hr))
	}
	drag.Release()
	w32.Ole32OleUninitialize.Call()
}

func (t *compositionDropTarget) webViewPoint(point *POINT) bool {
	if t.controller == nil {
		return false
	}
	ok, _, _ := w32.User32ScreenToClient.Call(t.hwnd, uintptr(unsafe.Pointer(point)))
	if ok == 0 {
		return false
	}
	bounds, err := t.controller.GetBounds()
	if err != nil || t.drag == nil {
		return false
	}
	point.X -= bounds.Left
	point.Y -= bounds.Top
	return true
}

func (t *compositionDropTarget) dragEnter(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	if !t.webViewPoint(&point) {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	return t.drag.DragEnter(data, keys, point, effect)
}

func (t *compositionDropTarget) dragOver(keys uint32, point POINT, effect *uint32) uintptr {
	if !t.webViewPoint(&point) {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	return t.drag.DragOver(keys, point, effect)
}

func (t *compositionDropTarget) dragLeave() uintptr {
	if t.drag == nil {
		return uintptr(windows.E_FAIL)
	}
	return t.drag.DragLeave()
}

func (t *compositionDropTarget) drop(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	if !t.webViewPoint(&point) {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	return t.drag.Drop(data, keys, point, effect)
}
