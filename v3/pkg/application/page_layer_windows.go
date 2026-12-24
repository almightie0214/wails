//go:build windows && !server

package application

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/internal/webview2/pkg/edge"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// The pages of a PageLayer report through these. Events run on the window's UI
// thread and must return promptly.
type (
	PageEvents        = edge.PageEvents
	PageState         = edge.PageState
	PageNavigation    = edge.PageNavigation
	PageKey           = edge.PageKey
	PageDownload      = edge.PageDownload
	PageWindowRequest = edge.PageWindowRequest
)

// pageStartTimeout is a backstop for a runtime that never answers.
const pageStartTimeout = 60 * time.Second

// PageLayer shows untrusted web pages behind the window's own WebView, whose
// document becomes transparent wherever it paints nothing. A page is seen and
// clicked through such a hole, while menus the document draws stay on top.
//
//wails:ignore
type PageLayer struct {
	window   *windowsWebviewWindow
	dataPath string
	pages    []*Page
	covered  bool
	hidden   bool  // The window itself is hidden or minimised.
	hover    *Page // Has the mouse. Nil is the window's own view, as below.
	focus    *Page // Had the keyboard last.
}

// Page is one web page of a PageLayer. Its methods can be called from any
// goroutine and return an error once the page or the window is closed.
//
//wails:ignore
type Page struct {
	layer   *PageLayer
	native  *edge.Page
	events  PageEvents
	bounds  Rect
	visible bool
	cursor  w32.HCURSOR
}

// PageLayer returns the window's layer, creating it on the first call. The
// window needs WebView2CompositionHosting. dataPath keeps the pages' cookies
// and must differ from the application's WebviewUserDataPath.
//
//wails:ignore
func (w *WebviewWindow) PageLayer(dataPath string) (layer *PageLayer, err error) {
	dataPath, err = filepath.Abs(dataPath)
	if err != nil {
		return nil, err
	}
	InvokeSync(func() {
		native, ok := w.impl.(*windowsWebviewWindow)
		switch {
		case !ok || w.isDestroyed() || !native.chromium.IsReady() || !native.chromium.CompositionControllerReady():
			err = errors.New("pages need an open window with composition hosting")
		case strings.EqualFold(dataPath, filepath.Clean(native.chromium.DataPath)):
			err = errors.New("pages must not share the window's user data")
		case native.pages == nil:
			layer = &PageLayer{window: native, dataPath: dataPath, hidden: !native.isVisible() || native.isMinimised()}
			native.pages = layer
			err = layer.attach()
		case !strings.EqualFold(native.pages.dataPath, dataPath):
			err = fmt.Errorf("the window's pages already use %s", native.pages.dataPath)
		default:
			layer = native.pages
		}
	})
	return layer, err
}

// attach ties the layer to the window's current WebView, which is replaced
// after its browser process dies.
func (l *PageLayer) attach() error {
	chromium := l.window.chromium
	chromium.SetBackgroundColour(0, 0, 0, 0)
	chromium.PageAtCallback = func(x, y int) *edge.Page {
		if page := l.at(x, y); page != nil {
			return page.native
		}
		return nil
	}
	if err := chromium.OnGotFocus(func() { l.focus = nil }); err != nil {
		return err
	}
	for _, page := range slices.Clone(l.pages) {
		if !page.native.IsReady() {
			page.close()
		} else if err := page.native.Attach(chromium); err != nil {
			globalApplication.error("page could not follow the rebuilt window: %v", err)
			if page.events.Failed != nil {
				page.events.Failed(true)
			}
		}
	}
	return nil
}

// NewPage creates a hidden, empty page. It waits for the page's WebView, which
// the UI thread creates, so it must not be called there.
func (l *PageLayer) NewPage(events PageEvents) (*Page, error) {
	return l.open(nil, events)
}

// Accept creates the page a NewWindow event asked for. The two pages can then
// call each other, and the new one navigates by itself.
func (l *PageLayer) Accept(request *PageWindowRequest, events PageEvents) (*Page, error) {
	return l.open(request, events)
}

// Refuse answers a NewWindow event without a page.
func (l *PageLayer) Refuse(request *PageWindowRequest) (err error) {
	InvokeSync(func() { err = request.Refuse() })
	return err
}

func (l *PageLayer) open(request *PageWindowRequest, events PageEvents) (*Page, error) {
	if globalApplication.impl.isOnMainThread() {
		return nil, errors.New("a page cannot be awaited on the UI thread")
	}
	page := &Page{layer: l, events: events}
	started := make(chan error, 1)
	InvokeSync(func() {
		if l.window == nil {
			started <- errors.New("the window is closed")
			return
		}
		page.native = l.window.chromium.NewPage(l.dataPath, page.track(events))
		page.native.SetCursorChangedCallback(page.setCursor)
		l.pages = append(l.pages, page)
		page.native.Start(l.window.hwnd, func(err error) { started <- err })
	})
	var err error
	select {
	case err = <-started:
	case <-time.After(pageStartTimeout):
		err = fmt.Errorf("the page did not start within %s", pageStartTimeout)
	}
	InvokeSync(func() {
		if err == nil {
			// Awake, as a page a script opened may finish without being shown.
			err = page.native.Chromium.Hide()
		}
		if request != nil {
			if err == nil {
				err = request.Accept(page.native)
			} else {
				_ = request.Refuse()
			}
		}
		if err != nil {
			page.close()
		}
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// SetCovered sends all mouse input to the window's own document. Use it while
// a menu or dialog of the document lies over a page.
func (l *PageLayer) SetCovered(covered bool) {
	InvokeSync(func() { l.covered = covered })
}

// Blur moves the keyboard from a page to the window's own document.
func (l *PageLayer) Blur() {
	InvokeSync(l.blur)
}

func (l *PageLayer) blur() {
	l.focus = nil
	if l.window != nil {
		l.window.focusWebView()
	}
}

func (l *PageLayer) close() {
	if l == nil {
		return
	}
	for _, page := range slices.Clone(l.pages) {
		page.close()
	}
	l.window = nil
}

func (l *PageLayer) at(x, y int) *Page {
	if l.covered {
		return nil
	}
	for _, page := range slices.Backward(l.pages) {
		if page.visible && page.bounds.Contains(Point{X: x, Y: y}) {
			return page
		}
	}
	return nil
}

func (l *PageLayer) setHidden(hidden bool) {
	if l == nil {
		return
	}
	l.hidden = hidden
	for _, page := range l.pages {
		_ = page.updateVisible()
	}
}

func (l *PageLayer) moved() {
	if l == nil {
		return
	}
	for _, page := range l.pages {
		_ = page.native.NotifyParentWindowPositionChanged()
	}
}

func (l *PageLayer) sendMouseInput(kind edge.COREWEBVIEW2_MOUSE_EVENT_KIND, keys edge.COREWEBVIEW2_MOUSE_EVENT_VIRTUAL_KEYS, data uint32, x, y int) error {
	const leave = edge.COREWEBVIEW2_MOUSE_EVENT_KIND_LEAVE
	if kind == leave {
		err := l.sendTo(l.hover, leave, 0, 0, 0, 0)
		l.setHover(nil)
		return err
	}
	// A pressed button keeps the view it was pressed in until it is released.
	if w32.GetCapture() != l.window.hwnd {
		if page := l.at(x, y); page != l.hover {
			_ = l.sendTo(l.hover, leave, 0, 0, 0, 0)
			l.setHover(page)
		}
	}
	return l.sendTo(l.hover, kind, keys, data, x, y)
}

func (l *PageLayer) sendTo(page *Page, kind edge.COREWEBVIEW2_MOUSE_EVENT_KIND, keys edge.COREWEBVIEW2_MOUSE_EVENT_VIRTUAL_KEYS, data uint32, x, y int) error {
	if page == nil {
		return l.window.chromium.SendMouseInput(kind, keys, data, x, y)
	}
	if kind != edge.COREWEBVIEW2_MOUSE_EVENT_KIND_LEAVE {
		x, y = x-page.bounds.X, y-page.bounds.Y
	}
	return page.native.SendMouseInput(kind, keys, data, x, y)
}

func (l *PageLayer) setHover(page *Page) {
	l.hover = page
	if page == nil {
		l.window.showCompositionCursor(l.window.viewCursor)
	} else {
		l.window.showCompositionCursor(page.cursor)
	}
}

// track adds what the layer itself needs to know to the caller's events.
func (p *Page) track(events PageEvents) PageEvents {
	focused, leaving := events.Focused, events.Leaving
	events.Focused = func() {
		p.layer.focus = p
		if focused != nil {
			focused()
		}
	}
	events.Leaving = func() {
		p.layer.blur()
		if leaving != nil {
			leaving()
		}
	}
	return events
}

func (p *Page) setCursor(cursor edge.HCURSOR, systemCursorID uint32) {
	if p.cursor = loadCompositionCursor(cursor, systemCursorID); p.layer.hover == p {
		p.layer.window.showCompositionCursor(p.cursor)
	}
}

func (p *Page) updateVisible() error {
	if p.visible && !p.layer.hidden {
		return p.native.Show()
	}
	return p.native.Hide()
}

// release gives the mouse and the keyboard back to the window's own document.
func (p *Page) release() {
	l := p.layer
	if l.hover == p {
		l.setHover(nil)
	}
	if l.focus == p {
		l.focus = nil
		if l.window.isFocused() {
			l.window.focusWebView()
		}
	}
}

func (p *Page) close() {
	if !slices.Contains(p.layer.pages, p) {
		return
	}
	p.layer.pages = slices.DeleteFunc(p.layer.pages, func(other *Page) bool { return other == p })
	p.visible = false
	p.events = PageEvents{}
	p.native.Close()
	p.release()
}

// do runs f on the UI thread while the page is open.
func (p *Page) do(f func() error) (err error) {
	InvokeSync(func() {
		if slices.Contains(p.layer.pages, p) {
			err = f()
		} else {
			err = errors.New("the page is closed")
		}
	})
	return err
}

// Close ends the page. Closing it again does nothing.
func (p *Page) Close() { InvokeSync(p.close) }

// SetBounds places the page in physical pixels of the window's client area,
// which are the document's CSS pixels times its devicePixelRatio.
func (p *Page) SetBounds(bounds Rect) error {
	return p.do(func() error {
		p.bounds = bounds
		return p.native.SetBounds(edge.Rect{
			Left: int32(bounds.X), Top: int32(bounds.Y),
			Right: int32(bounds.X + bounds.Width), Bottom: int32(bounds.Y + bounds.Height),
		})
	})
}

// SetVisible shows the page, or hides it and lets it sleep until it is shown. A
// hidden page that plays sound stays awake.
func (p *Page) SetVisible(visible bool) error {
	return p.do(func() error {
		p.visible = visible
		err := p.updateVisible()
		if !visible {
			p.release()
		}
		return err
	})
}

// Navigate opens an address. A failure to load it arrives in Changed. Check
// the scheme first: a javascript address runs inside the page on screen, and
// Navigating is not asked.
func (p *Page) Navigate(url string) error {
	return p.do(func() error { return p.native.Navigate(url) })
}

func (p *Page) Back() error    { return p.do(p.native.Back) }
func (p *Page) Forward() error { return p.do(p.native.Forward) }
func (p *Page) Reload() error  { return p.do(p.native.Reload) }
func (p *Page) Stop() error    { return p.do(p.native.Stop) }

// Focus moves the keyboard into the page.
func (p *Page) Focus() error {
	return p.do(func() error {
		p.native.Focus()
		return nil
	})
}

func (p *Page) OpenDevTools() error {
	return p.do(func() error {
		p.native.OpenDevToolsWindow()
		return nil
	})
}

// CancelDownload stops a download reported by the Download event.
func (p *Page) CancelDownload(id int) error {
	return p.do(func() error { return p.native.CancelDownload(id) })
}

// CallDevTools runs a protocol command in the page without opening a remote
// debugging port. done runs on the UI thread and must not block. An immediate
// error means that done is not called.
func (p *Page) CallDevTools(method, params string, done func(string, error)) error {
	return p.do(func() error { return p.native.CallDevTools(method, params, done) })
}
