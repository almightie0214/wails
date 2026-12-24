//go:build windows

package edge

import (
	"syscall"
	"unsafe"
)

// MSVC lays out adjacent overloads in reverse order, so each second slot below
// is the one taking a plain value and the first takes an animation or object.
type iDCompositionVisualVtbl struct {
	_IUnknownVtbl
	SetOffsetXAnimation        ComProc
	SetOffsetX                 ComProc
	SetOffsetYAnimation        ComProc
	SetOffsetY                 ComProc
	SetTransformObject         ComProc
	SetTransform               ComProc
	SetTransformParent         ComProc
	SetEffect                  ComProc
	SetBitmapInterpolationMode ComProc
	SetBorderMode              ComProc
	SetClipObject              ComProc
	SetClip                    ComProc
	SetContent                 ComProc
	AddVisual                  ComProc
	RemoveVisual               ComProc
}

type iDCompositionVisual struct {
	vtbl *iDCompositionVisualVtbl
}

func (v *iDCompositionVisual) AddRef() uintptr {
	ret, _, _ := v.vtbl.AddRef.Call(uintptr(unsafe.Pointer(v)))

	return ret
}

func (v *iDCompositionVisual) Release() uintptr {
	ret, _, _ := v.vtbl.Release.Call(uintptr(unsafe.Pointer(v)))

	return ret
}

// addVisual inserts child behind the sibling, or as the only child without one.
func (v *iDCompositionVisual) addVisual(child, behind *iDCompositionVisual) error {
	hr, _, _ := v.vtbl.AddVisual.Call(
		uintptr(unsafe.Pointer(v)),
		uintptr(unsafe.Pointer(child)),
		0,
		uintptr(unsafe.Pointer(behind)),
	)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

func (v *iDCompositionVisual) removeVisual(child *iDCompositionVisual) error {
	hr, _, _ := v.vtbl.RemoveVisual.Call(uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(child)))
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

// moveTo uses the matrix rather than the offsets because syscalls cannot pass
// a float32 by value on every architecture.
func (v *iDCompositionVisual) moveTo(x, y int32) error {
	matrix := [6]float32{1, 0, 0, 1, float32(x), float32(y)}
	hr, _, _ := v.vtbl.SetTransform.Call(uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(&matrix)))
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}
