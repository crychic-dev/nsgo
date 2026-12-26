//go:build android || nsgoandroidhost

package android

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestConnectPushWorksWithoutSurface verifies that a start for a push event (NSGO_PUSH=1 alone) runs the app's handler with the events the runtime sends, and that registrations, the list of distributors and closed notifications go through the same pipe.
func TestConnectPushWorksWithoutSurface(t *testing.T) {
	t.Setenv(pushEnv, "1")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	s := surface{out: w}
	s.connectBackgroundRefresh()
	defer func() {
		driver.ConnectPush(nil)
		driver.ConnectAndroidBackgroundControl(nil)
		if s.background != nil {
			s.background.close()
		}
	}()
	host := driver.CurrentPushHost()
	if s.background == nil || host == nil {
		t.Fatal("NSGO_PUSH=1 connected no push host")
	}
	wire := bufio.NewReader(r)
	read := func() backgroundCommand {
		t.Helper()
		kind, payload, err := readMessage(wire)
		if err != nil {
			t.Fatalf("readMessage: %v", err)
		}
		if kind != msgExtended || len(payload) < 2 || payload[0] != extBackgroundRefresh {
			t.Fatalf("got kind=%d payload=%x, want msgExtended extBackgroundRefresh", kind, payload)
		}
		var cmd backgroundCommand
		if err := json.Unmarshal(payload[1:], &cmd); err != nil {
			t.Fatalf("invalid extBackgroundRefresh JSON %q: %v", payload[1:], err)
		}
		return cmd
	}

	// Without a handler the events are done with: giving them again would change nothing.
	s.background.report([]byte(`{"op":"run","run":1,"kind":"push","events":[{"kind":"message","instance":"alice","message":"aGk="}]}`))
	if cmd := read(); cmd.Op != "done" || cmd.Run != 1 || !cmd.OK {
		t.Fatalf("a run without a handler ended with %+v", cmd)
	}

	var got []driver.PushEvent
	driver.SetPush(func(_ context.Context, h *driver.PushHost, events []driver.PushEvent) error {
		got = events
		return h.Run.CloseNotification("room:1")
	})
	defer driver.SetPush(nil)
	s.background.report([]byte(`{"op":"run","run":2,"kind":"push","events":[{"kind":"registered","instance":"alice","endpoint":"https://ntfy.sh/up1"},{"kind":"message","instance":"alice","message":"aGk="},{"kind":"failed","instance":"bob","reason":"NETWORK"}]}`))
	if cmd := read(); cmd.Op != "close_notification" || cmd.ID != "room:1" {
		t.Fatalf("CloseNotification sent %+v", cmd)
	}
	if cmd := read(); cmd.Op != "done" || cmd.Run != 2 || !cmd.OK {
		t.Fatalf("the run ended with %+v", cmd)
	}
	want := []driver.PushEvent{
		{Kind: "registered", Instance: "alice", Endpoint: "https://ntfy.sh/up1"},
		{Kind: "message", Instance: "alice", Message: []byte("hi")},
		{Kind: "failed", Instance: "bob", Failure: "NETWORK"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the handler heard %+v, want %+v", got, want)
	}

	if err := host.Register("io.heckel.ntfy", "alice", "Alice"); err != nil {
		t.Fatal(err)
	}
	if cmd := read(); cmd.Op != "push_register" || cmd.Distributor != "io.heckel.ntfy" || cmd.Instance != "alice" || cmd.Description != "Alice" {
		t.Errorf("Register sent %+v", cmd)
	}
	if err := host.Unregister("alice"); err != nil {
		t.Fatal(err)
	}
	if cmd := read(); cmd.Op != "push_unregister" || cmd.Instance != "alice" {
		t.Errorf("Unregister sent %+v", cmd)
	}

	type list struct {
		found []driver.PushDistributor
		err   error
	}
	answer := make(chan list, 1)
	go func() {
		found, err := host.Distributors()
		answer <- list{found, err}
	}()
	cmd := read()
	if cmd.Op != "push_distributors" || cmd.Seq == 0 {
		t.Fatalf("Distributors sent %+v", cmd)
	}
	s.background.report(fmt.Appendf(nil, `{"op":"distributors","seq":%d,"distributors":[{"id":"io.heckel.ntfy","name":"ntfy"}]}`, cmd.Seq))
	if l := <-answer; l.err != nil || !slices.Equal(l.found, []driver.PushDistributor{{ID: "io.heckel.ntfy", Name: "ntfy"}}) {
		t.Errorf("Distributors returned %+v", l)
	}

	type regList struct {
		found []driver.PushRegistration
		err   error
	}
	regAnswer := make(chan regList, 1)
	go func() {
		found, err := host.Registrations()
		regAnswer <- regList{found, err}
	}()
	cmd = read()
	if cmd.Op != "push_registrations" || cmd.Seq == 0 {
		t.Fatalf("Registrations sent %+v", cmd)
	}
	s.background.report(fmt.Appendf(nil, `{"op":"registrations","seq":%d,"registrations":[{"instance":"alice","distributor":"io.heckel.ntfy","active":true}]}`, cmd.Seq))
	if r := <-regAnswer; r.err != nil || !slices.Equal(r.found, []driver.PushRegistration{{Instance: "alice", Distributor: "io.heckel.ntfy", Active: true}}) {
		t.Errorf("Registrations returned %+v", r)
	}

	ctrl := driver.CurrentAndroidBackgroundControlHost()
	if ctrl == nil {
		t.Fatal("connectBackgroundRefresh did not connect AndroidBackgroundControlHost")
	}
	type statusRes struct {
		st  driver.AndroidBackgroundStatus
		err error
	}
	stCh := make(chan statusRes, 1)
	go func() {
		st, err := ctrl.Status("io.heckel.ntfy")
		stCh <- statusRes{st, err}
	}()
	cmd = read()
	if cmd.Op != "background_status" || cmd.PackageID != "io.heckel.ntfy" || cmd.Seq == 0 {
		t.Fatalf("Status sent %+v", cmd)
	}
	s.background.report(fmt.Appendf(nil, `{"op":"background_status","seq":%d,"status":{"ignoring_battery_optimizations":true,"background_restricted":false,"standby_bucket":10}}`, cmd.Seq))
	if res := <-stCh; res.err != nil || !res.st.IgnoringBatteryOptimizations || res.st.StandbyBucket != 10 {
		t.Errorf("Status returned %+v", res)
	}

	openCh := make(chan error, 1)
	go func() { openCh <- ctrl.OpenSettings("autostart", "") }()
	cmd = read()
	if cmd.Op != "open_background_settings" || cmd.Target != "autostart" || cmd.Seq == 0 {
		t.Fatalf("OpenSettings sent %+v", cmd)
	}
	s.background.report(fmt.Appendf(nil, `{"op":"background_settings","seq":%d,"opened":true}`, cmd.Seq))
	if err := <-openCh; err != nil {
		t.Errorf("OpenSettings returned %v", err)
	}
}
