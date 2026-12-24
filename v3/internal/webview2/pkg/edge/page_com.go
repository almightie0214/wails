//go:build windows

package edge

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The interfaces below are the parts of WebView2 that only a page needs. Each
// vtable lists its slots up to the last one used; TestPageVtables compares them
// with the generated bindings.

type pageView3 struct {
	vtbl *struct {
		iCoreWebView2Vtbl
		version2   [7]ComProc
		TrySuspend ComProc
	}
}

type pageView4 struct {
	vtbl *struct {
		iCoreWebView2Vtbl
		versions2And3       [12]ComProc
		frames              [2]ComProc
		AddDownloadStarting ComProc
	}
}

type pageView8 struct {
	vtbl *struct {
		iCoreWebView2Vtbl
		versions2Through7                [20]ComProc
		mute                             [4]ComProc
		AddIsDocumentPlayingAudioChanged ComProc
		removeChanged                    [1]ComProc
		GetIsDocumentPlayingAudio        ComProc
	}
}

type pageView18 struct {
	vtbl *struct {
		iCoreWebView2Vtbl
		versions2Through17            [56]ComProc
		AddLaunchingExternalUriScheme ComProc
	}
}

type pageNavigationStartingArgs struct {
	vtbl *struct {
		_IUnknownVtbl
		GetURI, GetIsUserInitiated, GetIsRedirected, GetRequestHeaders, GetCancel, PutCancel ComProc
	}
}

type pageNavigationCompletedArgs2 struct {
	vtbl *struct {
		_ICoreWebView2NavigationCompletedEventArgsVtbl
		GetHTTPStatusCode ComProc
	}
}

type pageNewWindowArgs struct {
	vtbl *struct {
		_IUnknownVtbl
		GetURI, PutNewWindow, GetNewWindow, PutHandled, GetHandled, GetIsUserInitiated, GetDeferral ComProc
	}
}

type pageDeferral struct {
	vtbl *struct {
		_IUnknownVtbl
		Complete ComProc
	}
}

type pageExternalArgs struct {
	vtbl *struct {
		_IUnknownVtbl
		GetURI, GetInitiatingOrigin, GetIsUserInitiated, GetCancel, PutCancel ComProc
	}
}

type pagePermissionArgs3 struct {
	vtbl *struct {
		iCoreWebView2PermissionRequestedEventArgsVtbl
		GetHandled, PutHandled, GetSavesInProfile, PutSavesInProfile ComProc
	}
}

type pageDownloadArgs struct {
	vtbl *struct {
		_IUnknownVtbl
		GetDownloadOperation, GetCancel, PutCancel, GetResultFilePath, PutResultFilePath, GetHandled, PutHandled ComProc
	}
}

type pageDownloadOperation struct {
	vtbl *struct {
		_IUnknownVtbl
		AddBytesReceivedChanged, RemoveBytesReceivedChanged       ComProc
		AddEstimatedEndTimeChanged, RemoveEstimatedEndTimeChanged ComProc
		AddStateChanged, RemoveStateChanged                       ComProc
		GetURI, GetContentDisposition, GetMimeType                ComProc
		GetTotalBytesToReceive, GetBytesReceived                  ComProc
		GetEstimatedEndTime, GetResultFilePath                    ComProc
		GetState, GetInterruptReason, Cancel                      ComProc
	}
}

// pageHandler adapts a Go function to any WebView2 callback of two arguments,
// which are a sender and its event, or an HRESULT and its result.
type pageHandler struct {
	vtbl   *pageHandlerVtbl
	invoke func(first uintptr, second unsafe.Pointer)
}

type pageHandlerVtbl struct {
	_IUnknownVtbl
	Invoke ComProc
}

var pageHandlerFn = pageHandlerVtbl{
	_IUnknownVtbl{
		QueryInterface: NewComProc(func(this *pageHandler, iid *GUID, out **pageHandler) uintptr {
			*out = nil
			if *iid != *iidUnknown {
				return uintptr(windows.E_NOINTERFACE)
			}
			handlerAddRef(unsafe.Pointer(this))
			*out = this
			return 0
		}),
		AddRef:  NewComProc(handlerAddRef),
		Release: NewComProc(handlerRelease),
	},
	NewComProc(func(this *pageHandler, first uintptr, second unsafe.Pointer) uintptr {
		this.invoke(first, second)
		return 0
	}),
}

func comError(hr, _ uintptr, _ error) error {
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

// comGet calls a property getter. BOOL and enumerations are read as int32.
func comGet[T int32 | int64 | *uint16 | unsafe.Pointer](get ComProc, object unsafe.Pointer) (value T, err error) {
	err = comError(get.Call(uintptr(object), uintptr(unsafe.Pointer(&value))))
	return value, err
}

func comString(get ComProc, object unsafe.Pointer) (string, error) {
	value, err := comGet[*uint16](get, object)
	if err != nil {
		return "", err
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	return windows.UTF16PtrToString(value), nil
}

func comBool(get ComProc, object unsafe.Pointer) (bool, error) {
	value, err := comGet[int32](get, object)
	return value != 0, err
}

func comPut(put ComProc, object unsafe.Pointer, value bool) error {
	return comError(put.Call(uintptr(object), uintptr(boolToInt(value))))
}

// comListen subscribes for the life of the object.
func comListen(add ComProc, object unsafe.Pointer, invoke func(sender uintptr, args unsafe.Pointer)) error {
	var token _EventRegistrationToken
	handler := &pageHandler{vtbl: &pageHandlerFn, invoke: invoke}
	return comError(add.Call(uintptr(object), uintptr(unsafe.Pointer(handler)), uintptr(unsafe.Pointer(&token))))
}

func comRelease(object unsafe.Pointer) {
	(*IUnknown)(object).Vtbl.CallRelease(object)
}

// comQuery returns nil when the installed runtime lacks the interface.
func comQuery[T any](object unsafe.Pointer, iid string) *T {
	var result *T
	_, _, _ = (*IUnknown)(object).Vtbl.QueryInterface.Call(uintptr(object), uintptr(unsafe.Pointer(NewGUID(iid))), uintptr(unsafe.Pointer(&result)))
	return result
}
