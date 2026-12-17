package build

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"200ug/morgul/internal/config"
	"200ug/morgul/internal/podman"
	"200ug/morgul/internal/util"
)

// Returns a container name and hostname that are guaranteed to be unique
// against the currently existing containers.
func UniqueContainerName(client podman.Client, projectName string) (string, string) {
	for {
		hostname := util.RandomHostname()
		name := fmt.Sprintf("%s-%s", projectName, hostname)
		if exists, _ := client.ContainerExists(name); !exists {
			return name, hostname
		}
	}
}

// Non-fatal conditions from a container launch, such as remapped host ports.
type LaunchResult struct {
	Warnings []string
}

// Builds and runs a brand new container, logging output to build.log. On
// success the spec is persisted to pod_spec.json.
func (s *Spec) Create(client podman.Client) (LaunchResult, error) {
	return s.create(client, probeHostPort)
}

func (s *Spec) create(client podman.Client, probe portProbe) (LaunchResult, error) {
	var res LaunchResult
	logFile, err := openLog(s.BuildCtx, "build.log")
	if err != nil {
		return res, err
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "### CONTAINER BUILD LOG ###\n")
	fmt.Fprintf(logFile, "Timestamp: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(logFile, "Image: %s\n", s.ImageTag)
	fmt.Fprintf(logFile, "Project: %s\n", s.ProjectPath)

	if err := s.buildImage(client, logFile); err != nil {
		return res, err
	}
	if err := s.launchContainer(client, logFile, probe, &res); err != nil {
		return res, err
	}
	return res, s.WriteToDisk()
}

// Stops and removes the old container instance, rebuilding the image only if
// it no longer exists, then runs a fresh container with the updated spec.
func (s *Spec) Recreate(client podman.Client) (LaunchResult, error) {
	return s.recreate(client, probeHostPort)
}

func (s *Spec) recreate(client podman.Client, probe portProbe) (LaunchResult, error) {
	var res LaunchResult
	logFile, err := openLog(s.BuildCtx, "recreate.log")
	if err != nil {
		return res, err
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "### CONTAINER RECREATE LOG ###\n")
	fmt.Fprintf(logFile, "Timestamp: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(logFile, "Image: %s\n", s.ImageTag)
	fmt.Fprintf(logFile, "Project: %s\n", s.ProjectPath)

	if !client.ImageExists(s.ImageTag) {
		if err := s.buildImage(client, logFile); err != nil {
			return res, err
		}
	} else {
		fmt.Fprintf(logFile, "Reusing existing image %s\n", s.ImageTag)
	}

	if exists, running := client.ContainerExists(s.ContainerName); exists {
		if running {
			if err := client.StopContainer(s.ContainerName, false); err != nil {
				return res, err
			}
		}
		if err := client.RemoveContainer(s.ContainerName); err != nil {
			return res, err
		}
	}

	if err := s.launchContainer(client, logFile, probe, &res); err != nil {
		return res, err
	}
	return res, s.WriteToDisk()
}

// Non-fatal conditions from a removal, such as an image that remains in use.
type RemoveResult struct {
	Warnings []string
}

// Removes the container, its image, and its scoped .morgul directory. The
// directory is cleaned up even when the image cannot be removed.
func (s *Spec) Remove(client podman.Client) (RemoveResult, error) {
	var res RemoveResult
	if err := client.RemoveContainer(s.ContainerName); err != nil {
		return res, err
	}
	warn, imageErr := removeImage(client, s.ImageTag)
	if warn != "" {
		res.Warnings = append(res.Warnings, warn)
	}
	dirErr := removeContainerDirs(s.ProjectPath, s.ContainerName)
	return res, errors.Join(imageErr, dirErr)
}

// Removes a container and its image using only listing-derived metadata, so it
// works even when the project root (and thus pod_spec.json) has been removed.
func RemoveContainerByInfo(client podman.Client, c podman.Container) (RemoveResult, error) {
	var res RemoveResult
	if err := client.RemoveContainer(c.Name); err != nil {
		return res, err
	}
	warn, imageErr := removeImage(client, c.ImageTag)
	if warn != "" {
		res.Warnings = append(res.Warnings, warn)
	}
	dirErr := removeContainerDirs(c.ProjectPath, c.Name)
	return res, errors.Join(imageErr, dirErr)
}

// Purges all containers, their images, named volumes, and .morgul
// directories. Containers whose pod_spec.json is missing are still removed,
// using listing-derived metadata. Container removal completes before images
// and volumes are touched, so shared resources survive until their last user
// is gone.
func Purge(client podman.Client, containers []podman.Container) error {
	var errs []error
	images := map[string]struct{}{}
	volumes := map[string]struct{}{}
	dirs := make([][2]string, 0, len(containers))

	for _, c := range containers {
		spec, specErr := LoadSpec(c.ProjectPath, c.Name)
		imageTag := c.ImageTag
		if specErr == nil && spec.ImageTag != "" {
			imageTag = spec.ImageTag
		}

		if err := client.RemoveContainer(c.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		if imageTag != "" {
			images[imageTag] = struct{}{}
		}
		if specErr == nil {
			for _, v := range spec.VirtualVolumes {
				volumes[v.Name] = struct{}{}
			}
		}
		dirs = append(dirs, [2]string{c.ProjectPath, c.Name})
	}

	for tag := range images {
		if _, err := removeImage(client, tag); err != nil {
			errs = append(errs, err)
		}
	}
	for name := range volumes {
		if err := client.RemoveVolume(name); err != nil {
			errs = append(errs, err)
		}
	}
	for _, d := range dirs {
		if err := removeContainerDirs(d[0], d[1]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Treats an image that is still used by another container as a warning
// instead of an error, so callers can keep it and continue cleanup.
func removeImage(client podman.Client, tag string) (string, error) {
	if tag == "" {
		return "", nil
	}
	if err := client.RemoveImage(tag); err != nil {
		if errors.Is(err, podman.ErrImageInUse) {
			return "image is still in use", nil
		}
		return "", err
	}
	return "", nil
}

// Resolves host ports before launching, retries when a chosen port is taken
// before podman binds it, and records remapped ports as warnings.
func (s *Spec) launchContainer(client podman.Client, out *os.File, probe portProbe, res *LaunchResult) error {
	requested := append([]config.PortMap(nil), s.Ports...)
	resolved, err := resolvePorts(s.Ports, probe)
	if err != nil {
		return err
	}
	s.Ports = resolved

	for attempt := 0; ; attempt++ {
		runErr := s.runContainer(client, out)
		if runErr == nil {
			warnings := portRemapWarnings(requested, s.Ports)
			for _, w := range warnings {
				fmt.Fprintf(out, "%s\n", w)
			}
			res.Warnings = append(res.Warnings, warnings...)
			return nil
		}
		if attempt >= maxPortRetries || len(s.Ports) == 0 {
			return runErr
		}

		free, probeErr := allPortsAvailable(s.Ports, probe)
		if probeErr != nil || free {
			return runErr
		}

		if rmErr := client.RemoveContainer(s.ContainerName); rmErr != nil {
			return fmt.Errorf("%w; cleanup failed: %w", runErr, rmErr)
		}
		next, err := resolvePorts(s.Ports, probe)
		if err != nil {
			return err
		}
		s.Ports = next
	}
}

func (s *Spec) buildImage(client podman.Client, out *os.File) error {
	return client.BuildImage(s.ImageTag, filepath.Join(s.BuildCtx, "Dockerfile.sd"), s.BuildCtx, s.BuildArgs, out)
}

func (s *Spec) runContainer(client podman.Client, out *os.File) error {
	opts := podman.RunOpts{
		Name:     s.ContainerName,
		Hostname: s.Hostname,
		Labels:   s.Labels(),
		Image:    s.ImageTag,
	}
	if !podman.IsDarwin() {
		// map host UID to the same UID inside the container ("dev" instead of
		// "root"); on darwin the VM handles UID/GID mapping transparently.
		opts.Userns = "--userns=keep-id"
	}
	if s.ProjectMount {
		dir := filepath.Base(s.ProjectPath)
		opts.Workdir = fmt.Sprintf("/home/dev/%s", dir)
		opts.Mounts = append(opts.Mounts, fmt.Sprintf("%s:/home/dev/%s", s.ProjectPath, dir))
	}
	for _, v := range s.VirtualVolumes {
		opts.Mounts = append(opts.Mounts, fmt.Sprintf("%s:%s:U", v.Name, v.Path))
	}
	for _, p := range s.Ports {
		opts.Ports = append(opts.Ports, fmt.Sprintf("%d:%d", p.Host, p.Container))
	}
	opts.EnvFiles = s.EnvFiles
	fmt.Fprintf(out, "\n### CONTAINER CREATE LOG ###\n")
	return client.RunContainer(opts, out)
}

func openLog(buildCtx, name string) (*os.File, error) {
	if err := os.MkdirAll(buildCtx, 0755); err != nil {
		return nil, err
	}
	return os.Create(filepath.Join(buildCtx, name))
}

func removeContainerDirs(projectPath, containerName string) error {
	if projectPath == "" || containerName == "" {
		return nil
	}
	sdDir := filepath.Join(projectPath, ".morgul")
	if err := os.RemoveAll(filepath.Join(sdDir, containerName)); err != nil {
		return err
	}
	entries, err := os.ReadDir(sdDir)
	if err != nil {
		// nothing to clean up if the parent doesn't exist or isn't readable
		return nil
	}
	if len(entries) == 0 {
		return os.Remove(sdDir)
	}
	return nil
}
