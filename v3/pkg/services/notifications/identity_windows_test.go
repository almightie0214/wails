package notifications

import (
	"github.com/wailsapp/wails/v3/internal/uuid"
	"golang.org/x/sys/windows/registry"
	"testing"
)

func TestWindowsNotificationDisplayName(t *testing.T) {
	wn := &windowsNotifier{appName: "Wails.NotificationTest." + uuid.New().String()}
	ns := &NotificationService{impl: wn}
	path := ToastRegistryPath + wn.appName
	t.Cleanup(func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && err != registry.ErrNotExist {
			t.Error(err)
		}
	})
	var activator string
	for _, name := range []string{"", "My application", "New name"} {
		ns.SetDisplayName(name)
		id, err := wn.registerIdentity()
		if err != nil {
			t.Fatal(err)
		}
		if id == "" || activator != "" && id != activator {
			t.Fatal("display name changed activator")
		}
		activator = id
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		label, _, err := key.GetStringValue("DisplayName")
		key.Close()
		if name == "" {
			name = wn.appName
		}
		if err != nil || label != name {
			t.Fatalf("label %q: %v", label, err)
		}
	}
}
