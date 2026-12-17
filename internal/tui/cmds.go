package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbletea"

	"200ug/morgul/internal/build"
	"200ug/morgul/internal/config"
	"200ug/morgul/internal/podman"
)

type containersMsg struct {
	containers []podman.Container
	err        error
}

type opResultMsg struct {
	err   error
	notif string
	warn  string
}

type refreshMsg struct{}
type notifTickMsg struct{}
type flushJMsg struct{}
type attachDoneMsg struct {
	err error
}

func listContainersCmd(client podman.Client) tea.Cmd {
	return func() tea.Msg {
		cs, err := client.ListContainers()
		return containersMsg{containers: cs, err: err}
	}
}

// Recurring tick that drives container-list refreshes.
func refreshLoop() tea.Cmd {
	return func() tea.Msg {
		time.Sleep(5 * time.Second)
		return refreshMsg{}
	}
}

func notifTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return notifTickMsg{} })
}

func createCmd(client podman.Client, bp *config.Blueprint, baseDockerfile, userHome, projectPath string) tea.Cmd {
	return func() tea.Msg {
		containerName, hostname := build.UniqueContainerName(client, filepath.Base(projectPath))
		if err := build.SubstituteDockerfile(bp, baseDockerfile, projectPath, containerName); err != nil {
			return opResultMsg{err: err}
		}
		if err := build.StageConfigs(bp, userHome, projectPath, containerName); err != nil {
			return opResultMsg{err: err}
		}
		defer build.CleanupStagedConfigs(projectPath, containerName)

		spec, err := build.NewSpec(bp, projectPath, containerName, hostname)
		if err != nil {
			return opResultMsg{err: err}
		}
		res, err := spec.Create(client)
		if err != nil {
			return opResultMsg{err: err}
		}
		return opResultMsg{notif: "Container created successfully", warn: strings.Join(res.Warnings, "; ")}
	}
}

func recreateCmd(client podman.Client, spec *build.Spec) tea.Cmd {
	return func() tea.Msg {
		res, err := spec.Recreate(client)
		if err != nil {
			return opResultMsg{err: err}
		}
		return opResultMsg{notif: "Container recreated successfully", warn: strings.Join(res.Warnings, "; ")}
	}
}

func removeCmd(client podman.Client, c podman.Container) tea.Cmd {
	return func() tea.Msg {
		spec, err := build.LoadSpec(c.ProjectPath, c.Name)
		if err != nil {
			// project root (and thus pod_spec.json) may be gone; infer from listing
			res, rmErr := build.RemoveContainerByInfo(client, c)
			if rmErr != nil {
				return opResultMsg{err: rmErr}
			}
			warns := append([]string{"spec missing; inferred from listing"}, res.Warnings...)
			return opResultMsg{notif: "Container removed successfully", warn: strings.Join(warns, "; ")}
		}
		res, err := spec.Remove(client)
		if err != nil {
			return opResultMsg{err: err}
		}
		return opResultMsg{notif: "Container removed successfully", warn: strings.Join(res.Warnings, "; ")}
	}
}

func stopCmd(client podman.Client, name string, force bool) tea.Cmd {
	return func() tea.Msg {
		if err := client.StopContainer(name, force); err != nil {
			// the desired state is already reached if the container is gone
			// or no longer running, so do not surface this as an error
			exists, running := client.ContainerExists(name)
			if !exists {
				return opResultMsg{notif: "Container no longer exists"}
			}
			if !running {
				return opResultMsg{notif: "Container is already stopped"}
			}
			return opResultMsg{err: err}
		}
		if force {
			return opResultMsg{notif: "Container killed successfully"}
		}
		return opResultMsg{notif: "Container stopped successfully"}
	}
}

func purgeCmd(client podman.Client, containers []podman.Container) tea.Cmd {
	return func() tea.Msg {
		if err := build.Purge(client, containers); err != nil {
			return opResultMsg{err: err}
		}
		return opResultMsg{notif: fmt.Sprintf("Purged %d containers", len(containers))}
	}
}

func attachCmd(client podman.Client, c podman.Container) tea.Cmd {
	return func() tea.Msg {
		if exists, running := client.ContainerExists(c.Name); exists && !running {
			if err := client.StartContainer(c.Name); err != nil {
				return attachDoneMsg{err: err}
			}
		}
		return tea.ExecProcess(client.AttachCmd(c.Name, config.DefaultShell, podman.DetachKeys), func(err error) tea.Msg {
			return attachDoneMsg{err: err}
		})()
	}
}
