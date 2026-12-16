//go:build windows

package edge

import "unsafe"

type ICoreWebView2CompositionController3Vtbl struct {
	ICoreWebView2CompositionControllerVtbl
	GetUIAProvider ComProc
	DragEnter      ComProc
	DragLeave      ComProc
	DragOver       ComProc
	Drop           ComProc
}

type ICoreWebView2CompositionController3 struct {
	Vtbl *ICoreWebView2CompositionController3Vtbl
}

func (i *ICoreWebView2CompositionController) GetICoreWebView2CompositionController3() *ICoreWebView2CompositionController3 {
	var result *ICoreWebView2CompositionController3
	iid := NewGUID("{9570570E-4D76-4361-9EE1-F04D0DBDFB1E}")
	hr, _, _ := i.Vtbl.QueryInterface.Call(uintptr(unsafe.Pointer(i)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)))
	if int32(hr) < 0 {
		return nil
	}
	return result
}

func (i *ICoreWebView2CompositionController3) Release() uintptr {
	ret, _, _ := i.Vtbl.Release.Call(uintptr(unsafe.Pointer(i)))
	return ret
}

// Return the original HRESULT and let WebView2 write directly to OLE's effect.
func (i *ICoreWebView2CompositionController3) DragEnter(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	return i.callWithData(i.Vtbl.DragEnter, data, keys, point, effect)
}

func (i *ICoreWebView2CompositionController3) DragLeave() uintptr {
	hr, _, _ := i.Vtbl.DragLeave.Call(uintptr(unsafe.Pointer(i)))
	return hr
}

func (i *ICoreWebView2CompositionController3) DragOver(keys uint32, point POINT, effect *uint32) uintptr {
	var hr uintptr
	if unsafe.Sizeof(uintptr(0)) == 4 {
		hr, _, _ = i.Vtbl.DragOver.Call(uintptr(unsafe.Pointer(i)), uintptr(keys), uintptr(point.X), uintptr(point.Y), uintptr(unsafe.Pointer(effect)))
	} else {
		hr, _, _ = i.Vtbl.DragOver.Call(uintptr(unsafe.Pointer(i)), uintptr(keys), point.uintptr(), uintptr(unsafe.Pointer(effect)))
	}
	return hr
}

func (i *ICoreWebView2CompositionController3) Drop(data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	return i.callWithData(i.Vtbl.Drop, data, keys, point, effect)
}

func (i *ICoreWebView2CompositionController3) callWithData(method ComProc, data *IDataObject, keys uint32, point POINT, effect *uint32) uintptr {
	var hr uintptr
	if unsafe.Sizeof(uintptr(0)) == 4 {
		hr, _, _ = method.Call(uintptr(unsafe.Pointer(i)), uintptr(unsafe.Pointer(data)), uintptr(keys), uintptr(point.X), uintptr(point.Y), uintptr(unsafe.Pointer(effect)))
	} else {
		hr, _, _ = method.Call(uintptr(unsafe.Pointer(i)), uintptr(unsafe.Pointer(data)), uintptr(keys), point.uintptr(), uintptr(unsafe.Pointer(effect)))
	}
	return hr
}
