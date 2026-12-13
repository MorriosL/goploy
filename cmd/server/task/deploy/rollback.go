// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/pipeline/docker"
	"github.com/zhenorzz/goploy/internal/pkg"
	"github.com/zhenorzz/goploy/internal/pkg/cmd"
)

// ErrRebuildRequired is only returned before any server switches releases.
var ErrRebuildRequired = errors.New("rollback requires a historical checkout")

// Rollback checks every destination before switching any symlink. A failed
// AfterDeploy must not trigger another deployment on the other servers.
func (gsync *Gsync) Rollback() error {
	serial := gsync.Project.DeployServerMode == "serial"
	var jobs []func() error
	for i, server := range gsync.ProjectServers {
		client, err := server.ToSSHConfig().Dial()
		if err != nil {
			return err
		}
		defer client.Close()
		run := func(command, input string) error {
			session, err := client.NewSession()
			if err != nil {
				return err
			}
			defer session.Close()
			session.Stdin = strings.NewReader(input)
			if output, err := session.CombinedOutput(command); err != nil {
				return fmt.Errorf("%w, output: %s", err, output)
			}
			return nil
		}
		index := 0
		if serial {
			index = i + 1
		}
		job, err := gsync.prepareRollback(server, index, run)
		if err != nil {
			return fmt.Errorf("server %s: %w", server.Server.Name, err)
		}
		jobs = append(jobs, job)
	}

	if serial {
		for _, job := range jobs {
			if err := job(); err != nil {
				return err
			}
		}
		return nil
	}

	results := make(chan error, len(jobs))
	for _, job := range jobs {
		go func() { results <- job() }()
	}
	var err error
	for range jobs {
		err = errors.Join(err, <-results)
	}
	return err
}

func (gsync *Gsync) prepareRollback(server model.ProjectServer, serial int, run func(command, input string) error) (func() error, error) {
	scripts, err := gsync.AfterDeployScripts(server, serial)
	if err != nil {
		return nil, err
	}
	for _, script := range scripts {
		// Docker builds use the local checkout, not the remote symlink.
		if script.Step != nil && script.Step.ImageOptions.Dockerfile != "" {
			return nil, fmt.Errorf("%w for Dockerfile build", ErrRebuildRequired)
		}
	}
	destDir := cmd.Join(gsync.Project.SymlinkPath, gsync.Project.LastPublishToken)
	if err := run("cd "+pkg.QuoteShellPath(server.Server.OS, destDir), ""); err != nil {
		return nil, fmt.Errorf("%w: check release directory: %v", ErrRebuildRequired, err)
	}
	return func() error {
		return gsync.switchRelease(server, destDir, scripts, run)
	}, nil
}

func (gsync *Gsync) switchRelease(server model.ProjectServer, destDir string, scripts []AfterDeployScript, run func(command, input string) error) error {
	project := gsync.Project
	// Send only the rendered scripts over the existing SSH connection. Keep
	// their contents out of the command line and never overwrite release files.
	commands := cmd.New(server.Server.OS)
	for _, script := range scripts {
		name := cmd.Join(destDir, script.Name)
		write := "set -C && cat > " + pkg.QuoteShellPath(server.Server.OS, name)
		if server.Server.OS == model.ServerOSWindows {
			ps := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$file = [IO.File]::Open(%s, 'CreateNew', 'Write')
try { [Console]::OpenStandardInput().CopyTo($file) } finally { $file.Dispose() }`, pkg.QuotePowerShellString(name))
			write = "powershell -NoProfile -EncodedCommand " + pkg.EncodePowerShell(ps)
		}
		if err := run(write, script.Content); err != nil {
			return fmt.Errorf("write rollback script: %w", err)
		}
		defer run(commands.Remove(name), "")
	}

	parts := []string{commands.Symlink(destDir, project.Path), commands.ChangeDirTime(destDir)}
	if len(scripts) > 0 && scripts[0].Step == nil {
		parts = append(parts, commands.Script(project.Script.AfterDeploy.Mode, cmd.Join(project.Path, scripts[0].Name)))
	}
	if err := run(strings.Join(parts, "&&"), ""); err != nil {
		return fmt.Errorf("switch release: %w", err)
	}

	if len(scripts) > 0 && scripts[0].Step != nil {
		cfg := docker.Config{ProjectID: project.ID, ProjectPath: project.Path, Server: server.Server}
		if err := cfg.Setup(); err != nil {
			return err
		}
		for _, script := range scripts {
			if output, err := cfg.Run(*script.Step); err != nil {
				return fmt.Errorf("run docker script: %w, output: %s", err, output)
			}
		}
	}
	return nil
}
