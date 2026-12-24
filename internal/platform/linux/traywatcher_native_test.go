//go:build linux && !android

package linux

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"github.com/nsgo-dev/nsgo/core"
)

// testTrayWatcher runs a StatusNotifierWatcher of the bus name on a thread and connection of its own, as a panel's is outside the app, and sends the items it is given. stop takes it off the bus.
func testTrayWatcher(t *testing.T, name string) (items chan string, stop func()) {
	t.Helper()
	trayBind()
	var contextNew func() uintptr
	var contextPush, contextPop, contextUnref func(uintptr)
	var contextIterate func(uintptr, int32) int32
	purego.RegisterLibFunc(&contextNew, glibLib, "g_main_context_new")
	purego.RegisterLibFunc(&contextPush, glibLib, "g_main_context_push_thread_default")
	purego.RegisterLibFunc(&contextPop, glibLib, "g_main_context_pop_thread_default")
	purego.RegisterLibFunc(&contextUnref, glibLib, "g_main_context_unref")
	purego.RegisterLibFunc(&contextIterate, glibLib, "g_main_context_iteration")
	items = make(chan string, 8)
	quit, done, ready := make(chan struct{}), make(chan struct{}), make(chan bool, 1)
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		context := contextNew()
		contextPush(context)
		defer func() { contextPop(context); contextUnref(context) }()
		bus := trayConnection()
		if bus == 0 {
			ready <- false
			return
		}
		defer closeTrayConnection(bus)
		info := gDBusNodeInfoNewForXML(cstr(`<node><interface name="`+name+`"><method name="RegisterStatusNotifierItem"><arg type="s" direction="in"/></method></interface></node>`), nil)
		vtable := &gDBusInterfaceVTable{MethodCall: purego.NewCallback(func(conn, sender, path, iface, method, params, invocation, data uintptr) {
			items <- variantString(params, 0)
			returnTray(invocation)
		})}
		gDBusConnectionRegisterObject(bus, cstr(trayWatcherPath), gDBusNodeInfoLookupInterface(info, cstr(name)), vtable, 0, 0, nil)
		acquired := false
		owner := gBusOwnNameOnConnection(bus, cstr(name), 0, purego.NewCallback(func(conn, name, data uintptr) { acquired = true }), 0, 0, 0)
		defer gBusUnownName(owner)
		for {
			select {
			case <-quit:
				return
			default:
			}
			if contextIterate(context, 0) == 0 {
				time.Sleep(time.Millisecond)
			}
			if acquired {
				acquired = false
				ready <- true
			}
		}
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Skip("no session bus")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the test's watcher did not get its name")
	}
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			close(quit)
			<-done
		}
	}
	t.Cleanup(stop)
	return items, stop
}

// TestTrayFollowsItsWatcher starts a tray without a StatusNotifierWatcher, then starts, stops and restarts one, under either name.
func TestTrayFollowsItsWatcher(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("no session bus")
	}
	if dbusHasStatusNotifierWatcher() {
		t.Skip("the session has a watcher of its own")
	}
	visible := make(chan bool, 16)
	startTestWindow(t, func(cx *core.Scope) core.Node {
		tray := cx.NewTray(core.TrayOptions{Tooltip: "watched"})
		cx.Effect(func() { visible <- tray.Visible() })
		return core.View{}
	}, Options{Title: "nsgo-tray-watcher", ID: "dev.nsgo.traywatcher", Width: 200, Height: 100})
	seen := func(what string, want bool) {
		t.Helper()
		for timeout := time.After(5 * time.Second); ; {
			select {
			case got := <-visible:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("%s: the tray's Visible did not become %v", what, want)
			}
		}
	}
	seen("without a watcher", false)
	for _, name := range []string{trayWatcher, trayWatcherAlt, trayWatcher} {
		items, stop := testTrayWatcher(t, name)
		select {
		case <-items:
		case <-time.After(5 * time.Second):
			t.Fatalf("the tray did not register with %s, which started after it", name)
		}
		seen(name+" started", true)
		stop()
		seen(name+" stopped", false)
	}
}
