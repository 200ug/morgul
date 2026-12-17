package build

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"200ug/morgul/internal/config"
	"200ug/morgul/internal/podman"
)

type fakeClient struct {
	removeErr error
	imageErr  error
	volumeErr error

	runErrors []error
	runOpts   []podman.RunOpts
	onRun     func()

	stopped []string
	removed []string
	images  []string
	volumes []string
	events  []string
}

func (f *fakeClient) ListContainers() ([]podman.Container, error) { return nil, nil }
func (f *fakeClient) BuildImage(string, string, string, map[string]string, io.Writer) error {
	return nil
}
func (f *fakeClient) RunContainer(opts podman.RunOpts, _ io.Writer) error {
	f.runOpts = append(f.runOpts, opts)
	if f.onRun != nil {
		f.onRun()
	}
	if len(f.runErrors) > 0 {
		err := f.runErrors[0]
		f.runErrors = f.runErrors[1:]
		return err
	}
	return nil
}
func (f *fakeClient) StartContainer(string) error { return nil }
func (f *fakeClient) StopContainer(name string, force bool) error {
	f.stopped = append(f.stopped, name)
	return nil
}
func (f *fakeClient) RemoveContainer(name string) error {
	f.events = append(f.events, "rm:"+name)
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removed = append(f.removed, name)
	return nil
}
func (f *fakeClient) RemoveImage(tag string) error {
	f.events = append(f.events, "rmi:"+tag)
	if f.imageErr != nil {
		return f.imageErr
	}
	f.images = append(f.images, tag)
	return nil
}
func (f *fakeClient) RemoveVolume(name string) error {
	f.events = append(f.events, "vol:"+name)
	if f.volumeErr != nil {
		return f.volumeErr
	}
	f.volumes = append(f.volumes, name)
	return nil
}
func (f *fakeClient) AttachCmd(string, string, string) *exec.Cmd { return nil }
func (f *fakeClient) ImageExists(string) bool                    { return false }
func (f *fakeClient) ContainerExists(string) (bool, bool)        { return false, false }

func TestRemoveContainerByInfo(t *testing.T) {
	projectDir := t.TempDir()
	name := "proj-atomics"
	os.MkdirAll(filepath.Join(projectDir, ".morgul", name), 0755)

	fc := &fakeClient{}
	c := podman.Container{Name: name, ImageTag: "localhost/morgul-golang-proj-abc", ProjectPath: projectDir}

	res, err := RemoveContainerByInfo(fc, c)
	if err != nil {
		t.Fatal(err)
	}

	if len(fc.stopped) != 0 {
		t.Errorf("should not stop a container before forced removal, got %v", fc.stopped)
	}
	if len(fc.removed) != 1 || fc.removed[0] != name {
		t.Errorf("remove calls: got %v", fc.removed)
	}
	if len(fc.images) != 1 || fc.images[0] != c.ImageTag {
		t.Errorf("image removals: got %v", fc.images)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".morgul")); !os.IsNotExist(err) {
		t.Error(".morgul dir should be removed when its last container is gone")
	}
}

func TestRemoveContainerByInfo_ImageInUse(t *testing.T) {
	projectDir := t.TempDir()
	name := "proj-atomics"
	os.MkdirAll(filepath.Join(projectDir, ".morgul", name), 0755)

	fc := &fakeClient{imageErr: podman.ErrImageInUse}
	c := podman.Container{Name: name, ImageTag: "shared-image", ProjectPath: projectDir}

	res, err := RemoveContainerByInfo(fc, c)
	if err != nil {
		t.Fatalf("image in use should not fail removal: %v", err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "image is still in use" {
		t.Errorf("warnings: got %v", res.Warnings)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".morgul")); !os.IsNotExist(err) {
		t.Error(".morgul dir should be removed even when the image is kept")
	}
}

func TestSpecRemove_ImageFailureStillCleansDirs(t *testing.T) {
	projectDir := t.TempDir()
	spec, err := NewSpec(testBlueprint("golang"), projectDir, "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.BuildCtx, 0755); err != nil {
		t.Fatal(err)
	}

	fc := &fakeClient{imageErr: errors.New("rmi failed")}
	res, err := spec.Remove(fc)
	if err == nil {
		t.Fatal("expected the image error to be returned")
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if len(fc.removed) != 1 || fc.removed[0] != spec.ContainerName {
		t.Errorf("remove calls: got %v", fc.removed)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".morgul")); !os.IsNotExist(err) {
		t.Error(".morgul dir should be removed even when image removal fails")
	}
}

func TestSpecRemove_ContainerFailureKeepsDirs(t *testing.T) {
	projectDir := t.TempDir()
	spec, err := NewSpec(testBlueprint("golang"), projectDir, "proj-atomics", "atomics")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.BuildCtx, 0755); err != nil {
		t.Fatal(err)
	}

	fc := &fakeClient{removeErr: errors.New("rm failed")}
	if _, err := spec.Remove(fc); err == nil {
		t.Fatal("expected the container error to be returned")
	}
	if len(fc.images) != 0 {
		t.Errorf("image should not be removed when the container remains: %v", fc.images)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".morgul")); err != nil {
		t.Error(".morgul dir should be kept when container removal fails")
	}
}

func TestPurge_FallsBackWhenSpecMissing(t *testing.T) {
	fc := &fakeClient{}
	containers := []podman.Container{
		{Name: "a-missing", ImageTag: "img-a", ProjectPath: filepath.Join(t.TempDir(), "gone")},
	}

	if err := Purge(fc, containers); err != nil {
		t.Fatal(err)
	}

	if len(fc.removed) != 1 || fc.removed[0] != "a-missing" {
		t.Errorf("remove calls: got %v", fc.removed)
	}
	if len(fc.images) != 1 || fc.images[0] != "img-a" {
		t.Errorf("image removals: got %v", fc.images)
	}
	if len(fc.stopped) != 0 {
		t.Errorf("should not stop a down container, got %v", fc.stopped)
	}
}

func TestPurge_CollectsVolumesFromSpecs(t *testing.T) {
	projectDir := t.TempDir()
	bp := &config.Blueprint{
		Name:           "golang",
		Modules:        []string{"golang"},
		VirtualVolumes: []config.VirtualVolume{{Name: "vol1", Path: "/x"}},
	}
	spec, err := NewSpec(bp, projectDir, "proj-ghola", "ghola")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.BuildCtx, 0755); err != nil {
		t.Fatal(err)
	}
	if err := spec.WriteToDisk(); err != nil {
		t.Fatal(err)
	}

	fc := &fakeClient{}
	containers := []podman.Container{
		{Name: "proj-ghola", ImageTag: "img", ProjectPath: projectDir},
	}

	if err := Purge(fc, containers); err != nil {
		t.Fatal(err)
	}

	if len(fc.volumes) != 1 || fc.volumes[0] != "vol1" {
		t.Errorf("volume removals: got %v", fc.volumes)
	}
}

func TestPurge_RemovesSharedImageAfterAllContainers(t *testing.T) {
	projectDir := t.TempDir()
	bp := testBlueprint("golang")

	var containers []podman.Container
	for _, name := range []string{"proj-atomics", "proj-sietch"} {
		spec, err := NewSpec(bp, projectDir, name, strings.TrimPrefix(name, "proj-"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(spec.BuildCtx, 0755); err != nil {
			t.Fatal(err)
		}
		if err := spec.WriteToDisk(); err != nil {
			t.Fatal(err)
		}
		containers = append(containers, podman.Container{
			Name:        spec.ContainerName,
			ImageTag:    spec.ImageTag,
			ProjectPath: projectDir,
		})
	}

	fc := &fakeClient{}
	if err := Purge(fc, containers); err != nil {
		t.Fatal(err)
	}

	if len(fc.removed) != 2 {
		t.Fatalf("remove calls: got %v", fc.removed)
	}
	if len(fc.images) != 1 || fc.images[0] != containers[0].ImageTag {
		t.Fatalf("image removals: got %v", fc.images)
	}

	lastRemove := -1
	imageRemove := -1
	for i, event := range fc.events {
		if strings.HasPrefix(event, "rm:") {
			lastRemove = i
		}
		if strings.HasPrefix(event, "rmi:") {
			imageRemove = i
		}
	}
	if imageRemove < lastRemove {
		t.Errorf("image removed before all containers: %v", fc.events)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".morgul")); !os.IsNotExist(err) {
		t.Error(".morgul dir should be removed after the last container is gone")
	}
}

func TestPurge_ContinuesAfterErrors(t *testing.T) {
	fc := &fakeClient{imageErr: errors.New("rmi failed")}
	projectDir := t.TempDir()
	containers := []podman.Container{
		{Name: "a-missing", ImageTag: "img-a", ProjectPath: projectDir},
		{Name: "b-missing", ImageTag: "img-b", ProjectPath: projectDir},
	}

	if err := Purge(fc, containers); err == nil {
		t.Fatal("expected joined image errors")
	}
	if len(fc.removed) != 2 {
		t.Errorf("purge should continue after resource errors, removed: %v", fc.removed)
	}
}
