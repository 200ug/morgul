package podman

import (
	"errors"
	"strings"
	"testing"
)

func TestCommandError(t *testing.T) {
	base := errors.New("exit status 125")

	if err := commandError(nil, []byte("ignored")); err != nil {
		t.Errorf("expected nil, got %v", err)
	}
	if err := commandError(base, nil); err != base {
		t.Errorf("expected the original error, got %v", err)
	}
	if err := commandError(base, []byte(" \n\t")); err != base {
		t.Errorf("expected the original error for empty output, got %v", err)
	}

	err := commandError(base, []byte("Error: no such container: foo\n"))
	if want := "no such container: foo: exit status 125"; err.Error() != want {
		t.Errorf("message: got %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, base) {
		t.Error("command error should wrap the original error")
	}

	err = commandError(base, []byte("\nError:  line one\nline two \n"))
	if want := "line one line two: exit status 125"; err.Error() != want {
		t.Errorf("multiline message: got %q, want %q", err.Error(), want)
	}

	long := strings.Repeat("x", maxCommandErrorLen+50)
	err = commandError(base, []byte(long))
	if !strings.HasPrefix(err.Error(), strings.Repeat("x", maxCommandErrorLen)+"...") {
		t.Errorf("long message was not capped: %q", err.Error())
	}
	if !strings.HasSuffix(err.Error(), ": exit status 125") {
		t.Errorf("exit status was lost: %q", err.Error())
	}
}

func TestNewContainer_ParsesNameLabelsAndModules(t *testing.T) {
	ps := psContainer{
		ID:    "abc123def456",
		Names: []string{"proj-atomics"},
		State: "running",
		Image: "morgul-golang-proj",
		Labels: map[string]string{
			LabelProjectPath: "/tmp/proj",
			LabelPreset:      "golang",
			LabelModules:     "base, nvim, golang",
		},
	}

	c := newContainer(ps)
	if c.Name != "proj-atomics" {
		t.Errorf("Name: got %q", c.Name)
	}
	if c.ImageTag != "morgul-golang-proj" {
		t.Errorf("ImageTag: got %q", c.ImageTag)
	}
	if c.ProjectPath != "/tmp/proj" {
		t.Errorf("ProjectPath: got %q", c.ProjectPath)
	}
	if c.Preset != "golang" {
		t.Errorf("Preset: got %q", c.Preset)
	}
	if len(c.Modules) != 3 || c.Modules[2] != "golang" {
		t.Errorf("Modules: got %v", c.Modules)
	}
	if !c.Running {
		t.Error("expected running state")
	}
}

func TestNewContainer_FallsBackToIDWithoutNames(t *testing.T) {
	ps := psContainer{ID: "abc123def456", State: "exited"}

	c := newContainer(ps)
	if c.Name != "abc123def456" {
		t.Errorf("Name: got %q, want ID fallback", c.Name)
	}
	if c.Running {
		t.Error("expected down state for exited container")
	}
}

func TestNewContainer_IgnoresEmptyModules(t *testing.T) {
	ps := psContainer{
		ID:     "abc123",
		Labels: map[string]string{LabelModules: " base, ,nvim "},
	}

	c := newContainer(ps)
	if len(c.Modules) != 2 || c.Modules[0] != "base" || c.Modules[1] != "nvim" {
		t.Errorf("Modules: got %v", c.Modules)
	}
}
