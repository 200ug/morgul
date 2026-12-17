package tui

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"200ug/morgul/internal/build"
	"200ug/morgul/internal/config"
	"200ug/morgul/internal/podman"
)

type fakeStopClient struct {
	podman.Client

	stopErr   error
	removeErr error
	imageErr  error
	exists    bool
	running   bool
}

func (f *fakeStopClient) StopContainer(string, bool) error {
	return f.stopErr
}

func (f *fakeStopClient) RemoveContainer(string) error {
	return f.removeErr
}

func (f *fakeStopClient) RemoveImage(string) error {
	return f.imageErr
}

func (f *fakeStopClient) ContainerExists(string) (bool, bool) {
	return f.exists, f.running
}

func (f *fakeStopClient) ImageExists(string) bool { return true }

func (f *fakeStopClient) RunContainer(podman.RunOpts, io.Writer) error { return nil }

func TestRecreateCmd_WarnsOnRemappedPort(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	bp := &config.Blueprint{
		Name:    "golang",
		Modules: []string{"golang"},
		Ports:   []config.PortMap{{Host: port, Container: 80}},
	}
	spec, err := build.NewSpec(bp, t.TempDir(), "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}

	msg, ok := recreateCmd(&fakeStopClient{}, spec)().(opResultMsg)
	if !ok {
		t.Fatalf("unexpected message type")
	}
	if msg.err != nil {
		t.Fatalf("unexpected error: %v", msg.err)
	}
	if msg.notif != "Container recreated successfully" {
		t.Errorf("notification: got %q", msg.notif)
	}
	if !strings.Contains(msg.warn, "remapped") {
		t.Errorf("expected a port remap warning, got %q", msg.warn)
	}
}

func TestRemoveCmd_WarnsWhenSpecMissingAndImageInUse(t *testing.T) {
	client := &fakeStopClient{imageErr: podman.ErrImageInUse}
	c := podman.Container{Name: "proj-atomics", ImageTag: "shared-image", ProjectPath: t.TempDir()}

	msg, ok := removeCmd(client, c)().(opResultMsg)
	if !ok {
		t.Fatalf("unexpected message type")
	}
	if msg.err != nil {
		t.Fatalf("unexpected error: %v", msg.err)
	}
	if msg.notif != "Container removed successfully" {
		t.Errorf("notification: got %q", msg.notif)
	}
	want := "spec missing; inferred from listing; image is still in use"
	if msg.warn != want {
		t.Errorf("warning: got %q, want %q", msg.warn, want)
	}
}

func TestStopCmd(t *testing.T) {
	stopErr := errors.New("exit status 125")

	tests := []struct {
		name      string
		force     bool
		stopErr   error
		exists    bool
		running   bool
		wantNotif string
		wantErr   bool
	}{
		{
			name:      "stop succeeds",
			exists:    true,
			running:   true,
			wantNotif: "Container stopped successfully",
		},
		{
			name:      "kill succeeds",
			force:     true,
			exists:    true,
			running:   true,
			wantNotif: "Container killed successfully",
		},
		{
			name:    "stop fails while running",
			stopErr: stopErr,
			exists:  true,
			running: true,
			wantErr: true,
		},
		{
			name:    "kill fails while running",
			force:   true,
			stopErr: stopErr,
			exists:  true,
			running: true,
			wantErr: true,
		},
		{
			name:      "stop fails when already stopped",
			stopErr:   stopErr,
			exists:    true,
			wantNotif: "Container is already stopped",
		},
		{
			name:      "kill fails when already stopped",
			force:     true,
			stopErr:   stopErr,
			exists:    true,
			wantNotif: "Container is already stopped",
		},
		{
			name:      "stop fails when container is missing",
			stopErr:   stopErr,
			wantNotif: "Container no longer exists",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeStopClient{stopErr: tt.stopErr, exists: tt.exists, running: tt.running}

			msg, ok := stopCmd(client, "proj-atomics", tt.force)().(opResultMsg)
			if !ok {
				t.Fatalf("unexpected message type")
			}
			if tt.wantErr && msg.err == nil {
				t.Fatal("expected an error")
			}
			if !tt.wantErr && msg.err != nil {
				t.Fatalf("unexpected error: %v", msg.err)
			}
			if msg.notif != tt.wantNotif {
				t.Errorf("notification: got %q, want %q", msg.notif, tt.wantNotif)
			}
		})
	}
}
