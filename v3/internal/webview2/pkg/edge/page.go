//go:build windows

package edge

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/internal/webview2/internal/w32"
	"golang.org/x/sys/windows"
)

// Page is an untrusted web document drawn behind the window's own WebView. It
// has no channel to the host: web messages and host objects are off,
// permissions are refused, and only its events and the DevTools protocol reach
// Go. Every method and event runs on the window's UI thread.
type Page struct {
	*Chromium
	events    PageEvents
	front     *Chromium
	visual    *iDCompositionVisual
	drop      dropView
	state     PageState
	arrived   bool   // The current navigation has put its document on screen.
	resting   bool   // Hidden, and to sleep once it is silent.
	refused   string // The address Navigating refused last.
	windows   []*PageWindowRequest
	downloads map[int]*pageDownloadOperation
	lastID    int
}

// PageState is what an address bar shows.
type PageState struct {
	URL, Title              string
	Loading                 bool
	CanGoBack, CanGoForward bool
	// Failure names why the page area is blank, such as "host-not-found" or
	// "unknown", which includes a refused connection.
	Failure string
	// HTTPStatus is the answer that brought the document, or 0 without one.
	HTTPStatus int
}

type PageNavigation struct {
	URL                       string
	UserInitiated, Redirected bool
}

type PageKey struct {
	Code             uint // Windows virtual key.
	Ctrl, Shift, Alt bool
}

type PageDownload struct {
	ID              int
	URL, Path       string
	Received, Total int64 // Total is -1 while unknown.
	Done            bool
	// Failure is the COREWEBVIEW2_DOWNLOAD_INTERRUPT_REASON of an interrupted
	// download.
	Failure int
}

// PageEvents are called on the window's UI thread and must return promptly.
// Any of them may be nil.
type PageEvents struct {
	// Navigating is asked before each main-frame navigation and redirect.
	// Nil or true lets it through.
	Navigating func(PageNavigation) bool
	Changed    func(PageState)
	// NewWindow must be answered with Accept or Refuse, now or later. The
	// script that opened the window waits. Nil refuses.
	NewWindow func(*PageWindowRequest)
	// CloseRequested reports window.close().
	CloseRequested func()
	// Download reports the start, progress and end of a download.
	Download func(PageDownload)
	// Refused reports a permission the page asked for and did not get.
	Refused func(permission, url string)
	// ExternalRefused reports an address for another program, which is not run.
	ExternalRefused func(url string)
	// Key sees accelerator keys first. True keeps the key from the page.
	Key func(PageKey) bool
	// Focused reports that the keyboard moved into the page.
	Focused func()
	// Leaving reports that Tab moved past the page's last or first element.
	Leaving func()
	// Failed reports a dead process. A dead browser needs a new page, a dead
	// document can be reloaded.
	Failed func(browser bool)
}

var pageFailures = []string{
	"unknown", "certificate-name", "certificate-expired", "client-certificate", "certificate-revoked", "certificate-invalid",
	"server-unreachable", "timeout", "invalid-response", "connection-aborted", "connection-reset", "disconnected",
	"cannot-connect", "host-not-found", "canceled", "redirect-failed", "unexpected", "authentication", "proxy-authentication",
}

var pagePermissions = []string{
	"unknown", "microphone", "camera", "geolocation", "notifications", "sensors", "clipboard", "multiple-downloads",
	"files", "autoplay", "fonts", "midi", "window-management",
}

func pageName(names []string, index int32) string {
	if index < 0 || int(index) >= len(names) {
		return names[0]
	}
	return names[index]
}

// NewPage prepares a page behind this instance, which must be composition
// hosted. dataPath must not be this instance's own data path.
func (e *Chromium) NewPage(dataPath string, events PageEvents) *Page {
	p := &Page{Chromium: NewChromium(), front: e, events: events, downloads: map[int]*pageDownloadOperation{}}
	p.page = p
	p.CompositionControllerEnabled = true
	p.DataPath = dataPath
	p.BrowserPath = e.BrowserPath
	// A page that failed to load is tried again only when the person asks. No
	// server gets the person's Windows login unasked, as localhost would.
	p.AdditionalBrowserArgs = []string{"--disable-auto-reload", "--auth-server-allowlist=none.invalid"}
	p.SetErrorCallback(e.globalErrorCallback)
	return p
}

// Start creates the WebView without waiting. done runs once on the UI thread;
// after an error the caller must Close the page, but not from within done.
func (p *Page) Start(hwnd uintptr, done func(error)) {
	p.embedded = func(err error) {
		p.embedded = nil
		if err == nil && !p.shuttingDown {
			err = p.configure()
		}
		done(err)
	}
	if err := p.startEmbedding(hwnd); err != nil {
		p.initializationFailed(err)
	}
}

// Attach moves the page behind a replacement of the window's own WebView.
func (p *Page) Attach(front *Chromium) error {
	bounds, err := p.controller.GetBounds()
	if err != nil {
		return err
	}
	p.detachVisual()
	p.front = front
	if err := p.attachController(p.compositionController); err != nil {
		return err
	}
	return front.compositionHost.movePage(p.visual, bounds.Left, bounds.Top)
}

func (p *Page) attachController(controller *ICoreWebView2CompositionController) (err error) {
	p.visual, err = p.front.compositionHost.addPage(controller)
	return err
}

func (p *Page) detachVisual() {
	if p.visual != nil {
		p.front.compositionHost.removePage(p.visual)
		p.visual = nil
	}
}

func (p *Page) Close() {
	if p.embedded != nil {
		p.embedded(errors.New("page was closed while starting"))
	}
	p.events = PageEvents{}
	for _, request := range slices.Clone(p.windows) {
		_ = request.Refuse()
	}
	for id := range p.downloads {
		p.endDownload(id)
	}
	if target := p.front.dropTarget; target != nil && target.over == &p.drop {
		target.over = nil
	}
	if p.drop.drag != nil {
		p.drop.drag.Release()
	}
	p.drop = dropView{}
	p.Chromium.Close()
	p.detachVisual()
}

func (p *Page) configure() error {
	settings, err := p.GetSettings()
	if err != nil {
		return err
	}
	defer settings.Release()
	view := unsafe.Pointer(p.webview)
	table := p.webview.vtbl
	steps := []func() error{
		func() error { return settings.PutIsWebMessageEnabled(false) },
		func() error { return settings.PutAreHostObjectsAllowed(false) },
		func() error { return settings.PutIsBuiltInErrorPageEnabled(false) },
		func() error { return p.PutIsGeneralAutofillEnabled(false) },
		func() error { return p.PutIsPasswordAutosaveEnabled(false) },
		func() error { return comListen(table.AddNavigationStarting, view, p.navigating) },
		func() error { return comListen(table.AddContentLoading, view, p.contentLoading) },
		func() error { return comListen(table.AddNavigationCompleted, view, p.navigated) },
		func() error { return comListen(table.AddSourceChanged, view, p.changed) },
		func() error { return comListen(table.AddHistoryChanged, view, p.changed) },
		func() error { return comListen(table.AddDocumentTitleChanged, view, p.changed) },
		func() error { return comListen(table.AddPermissionRequested, view, p.permission) },
		func() error { return comListen(table.AddNewWindowRequested, view, p.newWindow) },
		func() error { return comListen(table.AddWindowCloseRequested, view, p.closeRequested) },
		func() error { return comListen(p.controller.vtbl.AddGotFocus, unsafe.Pointer(p.controller), p.focused) },
		p.listenDownloads,
		p.listenExternal,
		p.listenAudio,
		func() error {
			return p.AddWebResourceRequestedFilterWithError("*", COREWEBVIEW2_WEB_RESOURCE_CONTEXT_DOCUMENT)
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return fmt.Errorf("configure page: %w", err)
		}
	}
	p.SetGlobalPermission(CoreWebView2PermissionStateDeny)
	p.WebResourceRequestedCallback = p.answerRefused
	p.AcceleratorKeyCallback = p.key
	p.MoveFocusRequestedCallback = p.leaving
	p.ProcessFailedCallback = p.failed
	p.drop = dropView{p.controller, p.compositionController.GetICoreWebView2CompositionController3()}
	return nil
}

func (p *Page) listenDownloads() error {
	view := comQuery[pageView4](unsafe.Pointer(p.webview), "{20d02d59-6df2-42dc-bd06-f98a694b1302}")
	if view == nil {
		return UnsupportedCapabilityError
	}
	defer comRelease(unsafe.Pointer(view))
	return comListen(view.vtbl.AddDownloadStarting, unsafe.Pointer(view), p.download)
}

func (p *Page) listenExternal() error {
	view := comQuery[pageView18](unsafe.Pointer(p.webview), "{7a626017-28be-49b2-b865-3ba2b3522d90}")
	if view == nil {
		return UnsupportedCapabilityError
	}
	defer comRelease(unsafe.Pointer(view))
	return comListen(view.vtbl.AddLaunchingExternalUriScheme, unsafe.Pointer(view), p.external)
}

func (p *Page) listenAudio() error {
	view := p.audio()
	if view == nil {
		return UnsupportedCapabilityError
	}
	defer comRelease(unsafe.Pointer(view))
	return comListen(view.vtbl.AddIsDocumentPlayingAudioChanged, unsafe.Pointer(view), func(uintptr, unsafe.Pointer) {
		if !p.resting || p.ready() != nil {
			return
		}
		if err := p.suspend(); err != nil {
			log.Printf("[WebView2] a page that became silent could not sleep: %v", err)
		}
	})
}

func (p *Page) audio() *pageView8 {
	return comQuery[pageView8](unsafe.Pointer(p.webview), "{E9632730-6E1E-43AB-B7B8-7B2C9E62E094}")
}

func (p *Page) ready() error {
	if p.webview == nil || p.shuttingDown {
		return errors.New("page is closed")
	}
	return nil
}

// Navigate reports only an address WebView2 rejects; the rest arrives in Changed.
func (p *Page) Navigate(url string) error {
	if err := p.ready(); err != nil {
		return err
	}
	return p.webview.Navigate(url)
}

func (p *Page) call(method func(*iCoreWebView2Vtbl) ComProc) error {
	if err := p.ready(); err != nil {
		return err
	}
	return comError(method(p.webview.vtbl).Call(uintptr(unsafe.Pointer(p.webview))))
}

func (p *Page) Back() error { return p.call(func(v *iCoreWebView2Vtbl) ComProc { return v.GoBack }) }
func (p *Page) Forward() error {
	return p.call(func(v *iCoreWebView2Vtbl) ComProc { return v.GoForward })
}
func (p *Page) Reload() error { return p.call(func(v *iCoreWebView2Vtbl) ComProc { return v.Reload }) }
func (p *Page) Stop() error   { return p.call(func(v *iCoreWebView2Vtbl) ComProc { return v.Stop }) }

// SetBounds places the page in physical pixels of the window's client area.
func (p *Page) SetBounds(bounds Rect) error {
	if err := p.ready(); err != nil {
		return err
	}
	if err := p.controller.PutBounds(bounds); err != nil {
		return err
	}
	return p.front.compositionHost.movePage(p.visual, bounds.Left, bounds.Top)
}

func (p *Page) Show() error {
	p.resting = false
	return p.Chromium.Show()
}

// Hide lets the page sleep until it is shown again, once it plays no sound.
func (p *Page) Hide() error {
	if err := p.ready(); err != nil {
		return err
	}
	if err := p.Chromium.Hide(); err != nil {
		return err
	}
	p.resting = true
	return p.suspend()
}

func (p *Page) suspend() error {
	if audio := p.audio(); audio != nil {
		playing, err := comBool(audio.vtbl.GetIsDocumentPlayingAudio, unsafe.Pointer(audio))
		comRelease(unsafe.Pointer(audio))
		if err != nil || playing {
			return err
		}
	}
	view := comQuery[pageView3](unsafe.Pointer(p.webview), "{A0D6DF20-3B92-416D-AA0C-437A9C727857}")
	if view == nil {
		return UnsupportedCapabilityError
	}
	defer comRelease(unsafe.Pointer(view))
	handler := &pageHandler{vtbl: &pageHandlerFn, invoke: func(hr uintptr, _ unsafe.Pointer) {
		if int32(hr) < 0 && !p.shuttingDown {
			log.Printf("[WebView2] TrySuspend failed: 0x%08x", uint32(hr))
		}
	}}
	return comError(view.vtbl.TrySuspend.Call(uintptr(unsafe.Pointer(view)), uintptr(unsafe.Pointer(handler))))
}

func (p *Page) navigating(_ uintptr, args unsafe.Pointer) {
	event := (*pageNavigationStartingArgs)(args)
	var to PageNavigation
	var err error
	to.URL, err = comString(event.vtbl.GetURI, args)
	to.UserInitiated, _ = comBool(event.vtbl.GetIsUserInitiated, args)
	to.Redirected, _ = comBool(event.vtbl.GetIsRedirected, args)
	p.refused, p.arrived = "", false
	// An address that cannot be read cannot be approved.
	if err != nil || p.events.Navigating != nil && !p.events.Navigating(to) {
		if err := comPut(event.vtbl.PutCancel, args, true); err != nil {
			log.Printf("[WebView2] page navigation could not be cancelled: %v", err)
			_ = p.Stop()
		}
		p.refused, _, _ = strings.Cut(to.URL, "#")
		return
	}
	p.state.Loading = true
	p.changed(0, nil)
}

// answerRefused keeps a refused navigation off the network: WebView2 only drops
// its document, and still sends the request once Navigating has answered.
func (p *Page) answerRefused(request *ICoreWebView2WebResourceRequest, args *ICoreWebView2WebResourceRequestedEventArgs) {
	if p.refused == "" {
		return
	}
	if url, err := request.GetUri(); err == nil {
		if url, _, _ = strings.Cut(url, "#"); url != p.refused {
			return
		}
	}
	response, err := p.environment.CreateWebResourceResponse(nil, 403, "Refused", "")
	if err == nil {
		err = args.PutResponse(response)
		_ = response.Release()
	}
	if err != nil {
		log.Printf("[WebView2] a refused page request could not be stopped: %v", err)
	}
}

func (p *Page) contentLoading(uintptr, unsafe.Pointer) {
	p.arrived = true
	p.state.Failure, p.state.HTTPStatus = "", 0
	p.changed(0, nil)
}

// navigated leaves Failure and HTTPStatus alone when the previous document
// stays, as after a cancelled navigation or a download.
func (p *Page) navigated(_ uintptr, args unsafe.Pointer) {
	event := (*ICoreWebView2NavigationCompletedEventArgs)(args)
	p.state.Loading = false
	if p.arrived {
		if extended := comQuery[pageNavigationCompletedArgs2](unsafe.Pointer(event), "{fdf8b738-ee1e-4db2-a329-8d7d7b74d792}"); extended != nil {
			status, _ := comGet[int32](extended.vtbl.GetHTTPStatusCode, unsafe.Pointer(extended))
			p.state.HTTPStatus = int(status)
			comRelease(unsafe.Pointer(extended))
		}
		// An HTTP error has a document of its own to show.
		if ok, err := event.GetIsSuccess(); err == nil && !ok && p.state.HTTPStatus == 0 {
			reason, _ := comGet[int32](event.vtbl.GetWebErrorStatus, unsafe.Pointer(event))
			p.state.Failure = pageName(pageFailures, reason)
		}
	}
	p.changed(0, nil)
}

func (p *Page) changed(uintptr, unsafe.Pointer) {
	if p.events.Changed == nil || p.webview == nil {
		return
	}
	view, table := unsafe.Pointer(p.webview), p.webview.vtbl
	p.state.URL, _ = comString(table.GetSource, view)
	p.state.Title, _ = comString(table.GetDocumentTitle, view)
	p.state.CanGoBack, _ = comBool(table.GetCanGoBack, view)
	p.state.CanGoForward, _ = comBool(table.GetCanGoForward, view)
	p.events.Changed(p.state)
}

// permission only reports: SetGlobalPermission already refuses the request.
func (p *Page) permission(_ uintptr, args unsafe.Pointer) {
	event := (*iCoreWebView2PermissionRequestedEventArgs)(args)
	// A remembered answer would refuse the next request without telling anyone.
	if extended := comQuery[pagePermissionArgs3](unsafe.Pointer(event), "{e61670bc-3dce-4177-86d2-c629ae3cb6ac}"); extended != nil {
		_ = comPut(extended.vtbl.PutSavesInProfile, unsafe.Pointer(extended), false)
		comRelease(unsafe.Pointer(extended))
	}
	if p.events.Refused != nil {
		kind, _ := comGet[int32](event.vtbl.GetPermissionKind, unsafe.Pointer(event))
		url, _ := comString(event.vtbl.GetURI, unsafe.Pointer(event))
		p.events.Refused(pageName(pagePermissions, kind), url)
	}
}

func (p *Page) external(_ uintptr, args unsafe.Pointer) {
	event := (*pageExternalArgs)(args)
	if err := comPut(event.vtbl.PutCancel, unsafe.Pointer(event), true); err != nil {
		log.Printf("[WebView2] external address could not be refused: %v", err)
	}
	if p.events.ExternalRefused != nil {
		url, _ := comString(event.vtbl.GetURI, unsafe.Pointer(event))
		p.events.ExternalRefused(url)
	}
}

func (p *Page) closeRequested(uintptr, unsafe.Pointer) {
	if p.events.CloseRequested != nil {
		p.events.CloseRequested()
	}
}

func (p *Page) focused(uintptr, unsafe.Pointer) {
	if p.events.Focused != nil {
		p.events.Focused()
	}
}

func (p *Page) leaving(COREWEBVIEW2_MOVE_FOCUS_REASON) bool {
	if p.events.Leaving == nil {
		return false
	}
	p.events.Leaving()
	return true
}

func (p *Page) key(code uint) bool {
	if p.events.Key == nil {
		return false
	}
	down := func(key uintptr) bool {
		state, _, _ := w32.User32GetKeyState.Call(key)
		return state&0x8000 != 0
	}
	return p.events.Key(PageKey{Code: code, Ctrl: down(windows.VK_CONTROL), Shift: down(windows.VK_SHIFT), Alt: down(windows.VK_MENU)})
}

func (p *Page) failed(_ *ICoreWebView2, args *ICoreWebView2ProcessFailedEventArgs) {
	kind, err := args.GetProcessFailedKind()
	if err != nil || p.events.Failed == nil {
		return
	}
	switch kind {
	case COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED:
		p.events.Failed(true)
	case COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED, COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_UNRESPONSIVE:
		p.events.Failed(false)
	}
}

// PageWindowRequest is a window a page's script or link wants to open.
type PageWindowRequest struct {
	URL           string
	UserInitiated bool
	page          *Page
	args          *pageNewWindowArgs
	deferral      *pageDeferral
}

func (p *Page) newWindow(_ uintptr, args unsafe.Pointer) {
	event := (*pageNewWindowArgs)(args)
	// Unhandled, WebView2 would open a window of its own.
	if err := comPut(event.vtbl.PutHandled, args, true); err != nil {
		log.Printf("[WebView2] new window could not be refused: %v", err)
	}
	if p.events.NewWindow == nil {
		return
	}
	request := &PageWindowRequest{page: p, args: event}
	var err error
	if request.URL, err = comString(event.vtbl.GetURI, args); err != nil {
		return
	}
	request.UserInitiated, _ = comBool(event.vtbl.GetIsUserInitiated, args)
	deferral, err := comGet[unsafe.Pointer](event.vtbl.GetDeferral, args)
	if err != nil {
		return
	}
	request.deferral = (*pageDeferral)(deferral)
	event.vtbl.AddRef.Call(uintptr(args))
	p.windows = append(p.windows, request)
	p.events.NewWindow(request)
}

// Accept gives the opener a page that has not navigated yet.
func (r *PageWindowRequest) Accept(page *Page) error {
	if r.args == nil {
		return errors.New("the window request was already answered")
	}
	if err := page.ready(); err != nil {
		return errors.Join(err, r.Refuse())
	}
	err := comError(r.args.vtbl.PutNewWindow.Call(uintptr(unsafe.Pointer(r.args)), uintptr(unsafe.Pointer(page.webview))))
	return errors.Join(err, r.Refuse())
}

// Refuse ends the request. window.open returns null.
func (r *PageWindowRequest) Refuse() error {
	if r.args == nil {
		return nil
	}
	r.page.windows = slices.DeleteFunc(r.page.windows, func(other *PageWindowRequest) bool { return other == r })
	err := comError(r.deferral.vtbl.Complete.Call(uintptr(unsafe.Pointer(r.deferral))))
	comRelease(unsafe.Pointer(r.deferral))
	comRelease(unsafe.Pointer(r.args))
	r.args, r.deferral = nil, nil
	return err
}

// download keeps WebView2's file name, which is new in the person's download
// folder, and replaces its flyout with events.
func (p *Page) download(_ uintptr, args unsafe.Pointer) {
	event := (*pageDownloadArgs)(args)
	pointer, err := comGet[unsafe.Pointer](event.vtbl.GetDownloadOperation, args)
	if err != nil || p.events.Download == nil {
		_ = comPut(event.vtbl.PutCancel, args, true)
		if err == nil {
			comRelease(pointer)
		}
		return
	}
	if err := comPut(event.vtbl.PutHandled, args, true); err != nil {
		log.Printf("[WebView2] download flyout could not be hidden: %v", err)
	}
	operation := (*pageDownloadOperation)(pointer)
	p.lastID++
	id := p.lastID
	p.downloads[id] = operation
	report := func(uintptr, unsafe.Pointer) { p.reportDownload(id) }
	if err := errors.Join(comListen(operation.vtbl.AddBytesReceivedChanged, pointer, report), comListen(operation.vtbl.AddStateChanged, pointer, report)); err != nil {
		log.Printf("[WebView2] download progress is unavailable: %v", err)
	}
	report(0, nil)
}

func (p *Page) reportDownload(id int) {
	operation := p.downloads[id]
	if operation == nil || p.events.Download == nil {
		return
	}
	object, table := unsafe.Pointer(operation), operation.vtbl
	d := PageDownload{ID: id}
	d.URL, _ = comString(table.GetURI, object)
	d.Path, _ = comString(table.GetResultFilePath, object)
	d.Received, _ = comGet[int64](table.GetBytesReceived, object)
	d.Total, _ = comGet[int64](table.GetTotalBytesToReceive, object)
	state, _ := comGet[int32](table.GetState, object)
	switch state {
	case 1: // Interrupted.
		reason, _ := comGet[int32](table.GetInterruptReason, object)
		d.Failure = int(reason)
	case 2: // Completed.
		d.Done = true
	}
	if state != 0 {
		p.endDownload(id)
	}
	p.events.Download(d)
}

func (p *Page) endDownload(id int) {
	if operation := p.downloads[id]; operation != nil {
		delete(p.downloads, id)
		comRelease(unsafe.Pointer(operation))
	}
}

// CancelDownload stops an unfinished download and removes its partial file.
func (p *Page) CancelDownload(id int) error {
	operation := p.downloads[id]
	if operation == nil {
		return errors.New("the download has already ended")
	}
	return comError(operation.vtbl.Cancel.Call(uintptr(unsafe.Pointer(operation))))
}
