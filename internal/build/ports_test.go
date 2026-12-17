package build

import (
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	"200ug/morgul/internal/config"
)

func TestResolvePorts(t *testing.T) {
	probeFor := func(busy map[int]bool) portProbe {
		return func(port int) (bool, error) { return !busy[port], nil }
	}

	tests := []struct {
		name    string
		ports   []config.PortMap
		busy    []int
		want    []config.PortMap
		wantErr bool
	}{
		{
			name: "no ports",
		},
		{
			name:  "all free",
			ports: []config.PortMap{{Host: 3000, Container: 3000}, {Host: 8080, Container: 80}},
			want:  []config.PortMap{{Host: 3000, Container: 3000}, {Host: 8080, Container: 80}},
		},
		{
			name:  "busy port increments",
			ports: []config.PortMap{{Host: 3000, Container: 3000}},
			busy:  []int{3000},
			want:  []config.PortMap{{Host: 3001, Container: 3000}},
		},
		{
			name:  "consecutive busy ports",
			ports: []config.PortMap{{Host: 3000, Container: 3000}},
			busy:  []int{3000, 3001},
			want:  []config.PortMap{{Host: 3002, Container: 3000}},
		},
		{
			name:  "later requested port is kept",
			ports: []config.PortMap{{Host: 3000, Container: 3000}, {Host: 3001, Container: 3001}},
			busy:  []int{3000},
			want:  []config.PortMap{{Host: 3002, Container: 3000}, {Host: 3001, Container: 3001}},
		},
		{
			name:  "duplicate requested ports",
			ports: []config.PortMap{{Host: 3000, Container: 3000}, {Host: 3000, Container: 4000}},
			want:  []config.PortMap{{Host: 3000, Container: 3000}, {Host: 3001, Container: 4000}},
		},
		{
			name:  "duplicate busy requested ports",
			ports: []config.PortMap{{Host: 3000, Container: 3000}, {Host: 3000, Container: 4000}},
			busy:  []int{3000},
			want:  []config.PortMap{{Host: 3001, Container: 3000}, {Host: 3002, Container: 4000}},
		},
		{
			name:    "exhausted port range",
			ports:   []config.PortMap{{Host: 65535, Container: 80}},
			busy:    []int{65535},
			wantErr: true,
		},
		{
			name:    "invalid port zero",
			ports:   []config.PortMap{{Host: 0, Container: 80}},
			wantErr: true,
		},
		{
			name:    "invalid port above range",
			ports:   []config.PortMap{{Host: 70000, Container: 80}},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			busy := map[int]bool{}
			for _, port := range tt.busy {
				busy[port] = true
			}

			got, err := resolvePorts(tt.ports, probeFor(busy))
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ports: got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolvePorts_ProbeError(t *testing.T) {
	sentinel := errors.New("probe failed")
	_, err := resolvePorts(
		[]config.PortMap{{Host: 3000, Container: 80}},
		func(int) (bool, error) { return false, sentinel },
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected the probe error, got %v", err)
	}
	if !strings.Contains(err.Error(), "checking host port 3000") {
		t.Errorf("error should include the port: %v", err)
	}
}

func TestPortRemapWarnings(t *testing.T) {
	requested := []config.PortMap{
		{Host: 3000, Container: 3000},
		{Host: 3001, Container: 3001},
	}
	resolved := []config.PortMap{
		{Host: 3002, Container: 3000},
		{Host: 3001, Container: 3001},
	}

	want := []string{"port 3000:3000 remapped to 3002:3000"}
	if got := portRemapWarnings(requested, resolved); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings: got %v, want %v", got, want)
	}
	if got := portRemapWarnings(requested, requested); len(got) != 0 {
		t.Errorf("unexpected warnings for unchanged ports: %v", got)
	}
}

func TestProbeHostPort_DetectsBoundPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	ok, err := probeHostPort(port)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Errorf("port %d is bound but was reported as available", port)
	}
}

func TestCreate_RemapsAndPersistsPorts(t *testing.T) {
	projectDir := t.TempDir()
	bp := testBlueprint("golang")
	bp.Ports = []config.PortMap{{Host: 3000, Container: 3000}}

	spec, err := NewSpec(bp, projectDir, "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}

	busy := map[int]bool{3000: true}
	fc := &fakeClient{}
	res, err := spec.create(fc, func(port int) (bool, error) { return !busy[port], nil })
	if err != nil {
		t.Fatal(err)
	}

	if len(fc.runOpts) != 1 || !reflect.DeepEqual(fc.runOpts[0].Ports, []string{"3001:3000"}) {
		t.Errorf("run ports: got %v", fc.runOpts)
	}
	wantWarn := []string{"port 3000:3000 remapped to 3001:3000"}
	if !reflect.DeepEqual(res.Warnings, wantWarn) {
		t.Errorf("warnings: got %v, want %v", res.Warnings, wantWarn)
	}

	loaded, err := LoadSpec(projectDir, spec.ContainerName)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Ports) != 1 || loaded.Ports[0].Host != 3001 {
		t.Errorf("persisted ports: got %v", loaded.Ports)
	}
}

func TestCreate_RetriesAfterPortRace(t *testing.T) {
	projectDir := t.TempDir()
	bp := testBlueprint("golang")
	bp.Ports = []config.PortMap{{Host: 3000, Container: 3000}}

	spec, err := NewSpec(bp, projectDir, "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}

	busy := map[int]bool{3000: true}
	fc := &fakeClient{runErrors: []error{errors.New("bind: address already in use")}}
	fc.onRun = func() { busy[3001] = true }

	res, err := spec.create(fc, func(port int) (bool, error) { return !busy[port], nil })
	if err != nil {
		t.Fatal(err)
	}

	if len(fc.runOpts) != 2 {
		t.Fatalf("expected 2 run attempts, got %d", len(fc.runOpts))
	}
	if !reflect.DeepEqual(fc.runOpts[0].Ports, []string{"3001:3000"}) {
		t.Errorf("first run ports: got %v", fc.runOpts[0].Ports)
	}
	if !reflect.DeepEqual(fc.runOpts[1].Ports, []string{"3002:3000"}) {
		t.Errorf("second run ports: got %v", fc.runOpts[1].Ports)
	}
	if len(fc.removed) != 1 || fc.removed[0] != spec.ContainerName {
		t.Errorf("failed container was not cleaned up: %v", fc.removed)
	}
	wantWarn := []string{"port 3000:3000 remapped to 3002:3000"}
	if !reflect.DeepEqual(res.Warnings, wantWarn) {
		t.Errorf("warnings: got %v, want %v", res.Warnings, wantWarn)
	}

	loaded, err := LoadSpec(projectDir, spec.ContainerName)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Ports) != 1 || loaded.Ports[0].Host != 3002 {
		t.Errorf("persisted ports: got %v", loaded.Ports)
	}
}

func TestCreate_DoesNotRetryWhenPortsStayFree(t *testing.T) {
	projectDir := t.TempDir()
	bp := testBlueprint("golang")
	bp.Ports = []config.PortMap{{Host: 3000, Container: 3000}}

	spec, err := NewSpec(bp, projectDir, "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("run failed")
	fc := &fakeClient{runErrors: []error{sentinel}}
	res, err := spec.create(fc, func(int) (bool, error) { return true, nil })
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected the run error, got %v", err)
	}
	if len(fc.runOpts) != 1 {
		t.Errorf("unexpected retry: %d run attempts", len(fc.runOpts))
	}
	if len(fc.removed) != 0 {
		t.Errorf("container should not be removed on a non-port failure: %v", fc.removed)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
}
