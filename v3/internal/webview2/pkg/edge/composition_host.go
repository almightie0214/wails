//go:build windows

package edge

import (
	"errors"
	"unsafe"
)

// compositionHost draws the window's WebView, and any pages behind it, as
// children of one root. An HWND carries only one target.
type compositionHost struct {
	device *iDCompositionDevice
	target *iDCompositionTarget
	root   *iDCompositionVisual
	visual *iDCompositionVisual
}

func newCompositionHost(hwnd uintptr) (_ *compositionHost, err error) {
	h := &compositionHost{}
	defer func() {
		if err != nil {
			h.release()
		}
	}()
	if h.device, err = dCompositionCreateDevice2(); err != nil {
		return nil, err
	}
	if h.target, err = h.device.CreateTargetForHwnd(hwnd, true); err != nil {
		return nil, err
	}
	if h.root, err = h.device.CreateVisual(); err != nil {
		return nil, err
	}
	if h.visual, err = h.device.CreateVisual(); err != nil {
		return nil, err
	}
	if err = h.root.addVisual(h.visual, nil); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *compositionHost) attachController(controller *ICoreWebView2CompositionController) error {
	if h == nil || h.device == nil || h.target == nil || h.visual == nil || controller == nil {
		return errors.New("direct composition host is not initialized")
	}
	if err := controller.PutRootVisualTarget((*IUnknown)(unsafe.Pointer(h.visual))); err != nil {
		return err
	}
	if err := h.target.SetRoot(h.root); err != nil {
		return err
	}
	return h.device.Commit()
}

// addPage returns a visual behind the window's own view. The caller releases
// it with removePage.
func (h *compositionHost) addPage(controller *ICoreWebView2CompositionController) (*iDCompositionVisual, error) {
	if h == nil || h.device == nil || controller == nil {
		return nil, errors.New("direct composition host is not initialized")
	}
	visual, err := h.device.CreateVisual()
	if err != nil {
		return nil, err
	}
	err = h.root.addVisual(visual, h.visual)
	if err == nil {
		err = controller.PutRootVisualTarget((*IUnknown)(unsafe.Pointer(visual)))
	}
	if err == nil {
		err = h.device.Commit()
	}
	if err != nil {
		h.removePage(visual)
		return nil, err
	}
	return visual, nil
}

func (h *compositionHost) movePage(visual *iDCompositionVisual, x, y int32) error {
	if h == nil || h.device == nil || visual == nil {
		return errors.New("direct composition host is not initialized")
	}
	if err := visual.moveTo(x, y); err != nil {
		return err
	}
	return h.device.Commit()
}

func (h *compositionHost) removePage(visual *iDCompositionVisual) {
	if h != nil && h.root != nil {
		_ = h.root.removeVisual(visual)
		_ = h.device.Commit()
	}
	visual.Release()
}

func (h *compositionHost) release() {
	if h == nil {
		return
	}
	if h.visual != nil {
		h.visual.Release()
		h.visual = nil
	}
	if h.root != nil {
		h.root.Release()
		h.root = nil
	}
	if h.target != nil {
		h.target.Release()
		h.target = nil
	}
	if h.device != nil {
		h.device.Release()
		h.device = nil
	}
}
