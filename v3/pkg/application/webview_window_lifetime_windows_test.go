//go:build windows && !server && !cef

package application

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
	"unsafe"
	"weak"

	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

// Use a fresh application and message loop, with no other tests opening
// process handles. Both Close and the title bar must release the last window
// while the application (e.g. a tray app) continues running.
func TestLiveWindowRecreation(t *testing.T) {
	const profile = "WAILS_WINDOW_RECREATION_PROFILE"
	if os.Getenv(profile) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLiveWindowRecreation$")
		cmd.Env = append(os.Environ(), profile+"="+t.TempDir())
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	app := New(Options{Windows: WindowsOptions{DisableQuitOnLastWindowClosed: true, WebviewUserDataPath: os.Getenv(profile)}})
	app.Event.OnApplicationEvent(events.Windows.ApplicationStarted, func(*ApplicationEvent) {
		defer app.Quit()
		before, err := processHandleCount()
		if err != nil {
			t.Error(err)
			return
		}
		getGUIResources := windows.NewLazySystemDLL("user32.dll").NewProc("GetGuiResources")
		gdiCount := func() uintptr {
			count, _, _ := getGUIResources.Call(uintptr(windows.CurrentProcess()), 0) // GR_GDIOBJECTS
			return count
		}
		var firstGDI uintptr
		var closed []weak.Pointer[WebviewWindow]
		for i := range 4 {
			ready := make(chan struct{}, 1)
			w := NewWindow(WebviewWindowOptions{Hidden: true, HTML: "<p>Lifetime test</p>"})
			w.OnWindowEvent(events.Windows.WebViewNavigationCompleted, func(*WindowEvent) { ready <- struct{}{} })
			app.Window.Add(w)
			w.Run()
			select {
			case <-ready:
			case <-time.After(20 * time.Second):
				t.Error("navigation timed out")
				return
			}
			closed = append(closed, weak.Make(w))
			if i%2 == 0 {
				w.Close()
			} else if !w32.PostMessage(w32.HWND(w.NativeWindow()), w32.WM_CLOSE, 0, 0) {
				t.Error("posting WM_CLOSE failed")
				return
			}
			deadline := time.Now().Add(10 * time.Second)
			for len(app.Window.GetAll()) != 0 {
				if time.Now().After(deadline) {
					t.Error("window did not close")
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			if i == 0 {
				firstGDI = gdiCount()
			}
		}
		// WebView2 can finish shutting down after the native window is gone.
		deadline := time.Now().Add(5 * time.Second)
		for {
			runtime.GC()
			live := 0
			for _, ref := range closed {
				if ref.Value() != nil {
					live++
				}
			}
			after, err := processHandleCount()
			if err != nil {
				t.Error(err)
				return
			}
			gdi := gdiCount()
			if live == 0 && after <= before && gdi <= firstGDI {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("retained %d closed windows, process handles %d -> %d, GDI objects %d -> %d", live, before, after, firstGDI, gdi)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	if err := app.Run(); err != nil {
		t.Fatal(err)
	}
}

// Count process handles only. Thread pool growth changes the total handle
// count independently of WebView2. Use our own process as the type exemplar.
func processHandleCount() (int, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, windows.GetCurrentProcessId())
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	// PROCESS_HANDLE_SNAPSHOT_INFORMATION and PROCESS_HANDLE_TABLE_ENTRY_INFO.
	var snapshot struct {
		count, reserved uintptr
		entries         [4096]struct {
			handle                                   windows.Handle
			handles, pointers                        uintptr
			access, objectType, attributes, reserved uint32
		}
	}
	err = windows.NtQueryInformationProcess(windows.CurrentProcess(), windows.ProcessHandleInformation, unsafe.Pointer(&snapshot), uint32(unsafe.Sizeof(snapshot)), nil)
	if err != nil {
		return 0, err
	}
	entries := snapshot.entries[:snapshot.count]
	for _, entry := range entries {
		if entry.handle != h {
			continue
		}
		count := 0
		for _, other := range entries {
			if other.objectType == entry.objectType {
				count++
			}
		}
		return count - 1, nil
	}
	return 0, fmt.Errorf("own process handle missing from snapshot")
}
