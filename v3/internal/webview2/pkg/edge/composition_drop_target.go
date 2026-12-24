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
	vtbl   *dropTargetVtbl
	hwnd   uintptr
	view   dropView
	pageAt func(x, y int) *Page
	over   *dropView    // The view that has been told of the current drag.
	data   *IDataObject // Held for the length of the drag, to enter another view.
}

// dropView is one WebView in the window that a drag can enter.
type dropView struct {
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
	t := &compositionDropTarget{vtbl: &compositionDropVtbl, hwnd: hwnd, view: dropView{controller, drag}}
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
	drag := t.view.drag
	t.view = dropView{}
	t.pageAt = nil
	t.end()
	hr, _, _ := w32.Ole32RevokeDragDrop.Call(t.hwnd)
	if int32(hr) < 0 {
		log.Printf("[WebView2] RevokeDragDrop failed: 0x%08x", uint32(hr))
	}
	drag.Release()
	w32.Ole32OleUninitialize.Call()
}

// end forgets the drag, or a view that is closing under it.
func (t *compositionDropTarget) end() {
	t.over = nil
	if t.data != nil {
		t.data.Vtbl.Release.Call(uintptr(unsafe.Pointer(t.data)))
		t.data = nil
	}
}

// viewAt finds the view under a screen point and makes the point relative to it.
func (t *compositionDropTarget) viewAt(point *POINT) *dropView {
	if t.view.drag == nil {
		return nil
	}
	ok, _, _ := w32.User32ScreenToClient.Call(t.hwnd, uintptr(unsafe.Pointer(point)))
	if ok == 0 {
		return nil
	}
	view := &t.view
	if t.pageAt != nil {
		if page := t.pageAt(int(point.X), int(point.Y)); page != nil && page.drop.drag != nil {
			view = &page.drop
		}
	}
	bounds, err := view.controller.GetBounds()
	if err != nil {
		return nil
	}
	point.X -= bounds.Left
	point.Y -= bounds.Top
	return view
}

// enter tells the view under the pointer of the drag, and the one it came from
// that the drag has left.
func (t *compositionDropTarget) enter(view *dropView, keys uint32, point POINT, effect *uint32) uintptr {
	if t.over != nil {
		t.over.drag.DragLeave()
	}
	t.over = view
	return view.drag.DragEnter(t.data, keys, point, effect)
}

func (t *compositionDropTarget) dragEnter(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	t.end()
	view := t.viewAt(&point)
	if view == nil {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	data.Vtbl.AddRef.Call(uintptr(unsafe.Pointer(data)))
	t.data = data
	return t.enter(view, keys, point, effect)
}

func (t *compositionDropTarget) dragOver(keys uint32, point POINT, effect *uint32) uintptr {
	view := t.viewAt(&point)
	if view == nil || t.data == nil {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	if view != t.over {
		return t.enter(view, keys, point, effect)
	}
	return view.drag.DragOver(keys, point, effect)
}

func (t *compositionDropTarget) dragLeave() uintptr {
	over := t.over
	t.end()
	if over == nil {
		return uintptr(windows.E_FAIL)
	}
	return over.drag.DragLeave()
}

func (t *compositionDropTarget) drop(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	view := t.viewAt(&point)
	if view == nil || t.data == nil {
		*effect = 0
		return uintptr(windows.E_FAIL)
	}
	if view != t.over {
		allowed := *effect
		t.enter(view, keys, point, &allowed)
	}
	t.end()
	return view.drag.Drop(data, keys, point, effect)
}
