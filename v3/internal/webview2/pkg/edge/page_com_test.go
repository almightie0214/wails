//go:build windows

package edge

import (
	"reflect"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/internal/webview2/pkg/webview2"
)

// A wrong slot calls another COM method, often without an error, so every slot
// a page uses is compared with the generated bindings.
func TestPageVtables(t *testing.T) {
	for _, pair := range []struct{ page, generated any }{
		{pageView3{}, webview2.ICoreWebView2_3Vtbl{}},
		{pageView4{}, webview2.ICoreWebView2_4Vtbl{}},
		{pageView8{}, webview2.ICoreWebView2_8Vtbl{}},
		{pageView18{}, webview2.ICoreWebView2_18Vtbl{}},
		{pageNavigationStartingArgs{}, webview2.ICoreWebView2NavigationStartingEventArgsVtbl{}},
		{pageNavigationCompletedArgs2{}, webview2.ICoreWebView2NavigationCompletedEventArgs2Vtbl{}},
		{pageNewWindowArgs{}, webview2.ICoreWebView2NewWindowRequestedEventArgsVtbl{}},
		{pageDeferral{}, webview2.ICoreWebView2DeferralVtbl{}},
		{pageExternalArgs{}, webview2.ICoreWebView2LaunchingExternalUriSchemeEventArgsVtbl{}},
		{pagePermissionArgs3{}, webview2.ICoreWebView2PermissionRequestedEventArgs3Vtbl{}},
		{pageDownloadArgs{}, webview2.ICoreWebView2DownloadStartingEventArgsVtbl{}},
		{pageDownloadOperation{}, webview2.ICoreWebView2DownloadOperationVtbl{}},
	} {
		want := vtableSlots(reflect.TypeOf(pair.generated), 0)
		page := reflect.TypeOf(pair.page)
		for name, slot := range vtableSlots(page.Field(0).Type.Elem(), 0) {
			if at, ok := want[name]; !ok || at != slot {
				t.Errorf("%s.%s is slot %d, want %d (known: %v)", page.Name(), name, slot, at, ok)
			}
		}
	}
}

// vtableSlots maps lower-case method names to their slots. Arrays are padding.
func vtableSlots(table reflect.Type, offset uintptr) map[string]uintptr {
	slots := map[string]uintptr{}
	for i := range table.NumField() {
		field := table.Field(i)
		at := offset + field.Offset
		switch {
		case field.Anonymous:
			for name, slot := range vtableSlots(field.Type, at) {
				slots[name] = slot
			}
		case field.Type.Kind() != reflect.Array:
			slots[strings.ToLower(field.Name)] = at / reflect.TypeFor[uintptr]().Size()
		}
	}
	return slots
}
