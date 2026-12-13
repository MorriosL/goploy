// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/repo"
)

func TestAfterDeployVariables(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	const fields = "${COMMIT_ID} ${COMMIT_SHORT_ID} ${COMMIT_TAG} ${COMMIT_BRANCH} ${COMMIT_TIMESTAMP}"
	const freeText = "${COMMIT_AUTHOR} ${COMMIT_MESSAGE}"
	const want = id + " 012345 v1.0 origin/feature/demo 1700000000"
	gsync := Gsync{
		Project: model.Project{Branch: "main"},
		CommitInfo: repo.CommitInfo{
			Commit: id, Tag: "v1.0", Branch: "origin/feature/demo", Timestamp: 1700000000,
			Author: "Alice", Message: "Fix typo",
		},
	}
	gsync.Project.Script.AfterDeploy.Content = "${PROJECT_BRANCH} " + fields + " " + freeText
	files, err := gsync.AfterDeployScripts(model.ProjectServer{}, 0)
	if err != nil || len(files) != 1 || files[0].Content != "main "+want+" "+freeText {
		t.Fatalf("after deploy files = %+v, err = %v", files, err)
	}
	if got := gsync.CommitInfo.ReplaceVars(fields + " " + freeText); got != want+" Alice Fix typo" {
		t.Errorf("local variables = %q", got)
	}
}

func TestAfterDeployCompatibility(t *testing.T) {
	server := model.ProjectServer{Server: model.Server{Name: "worker"}}
	gsync := Gsync{
		ProjectServers: model.ProjectServers{server, {}},
		CommitInfo:     repo.CommitInfo{Tag: "v1+$x", Branch: "topic/$x"},
	}
	gsync.Project.Script.CustomVariables = []model.ProjectScriptCustomVariable{
		{Name: "MODE", Value: "test"}, {Name: "COMMIT_TAG", Value: "custom"},
		{Name: "LITERAL", Value: "${COMMIT_ID}"},
	}
	gsync.Project.Script.AfterDeploy.Content = "echo ${SERVER_NAME} ${SERVER_SERIAL_NUMBER}/${SERVER_TOTAL_NUMBER} ${MODE} ${COMMIT_TAG} ${HOME}"
	files, err := gsync.AfterDeployScripts(server, 1)
	if err != nil || len(files) != 1 || files[0].Content != "echo worker 1/2 test custom ${HOME}" {
		t.Fatalf("legacy script = %+v, err = %v", files, err)
	}

	gsync.Project.Script.AfterDeploy.Content = "echo ${LITERAL}"
	files, err = gsync.AfterDeployScripts(server, 1)
	if err != nil || len(files) != 1 || files[0].Content != "echo ${COMMIT_ID}" {
		t.Fatalf("custom value was expanded again: %+v, err = %v", files, err)
	}

	for _, id := range []string{"r42", ""} {
		info := repo.CommitInfo{Commit: id}
		if got := info.ReplaceDeployVars("${COMMIT_ID}:${COMMIT_SHORT_ID}:${COMMIT_TAG}"); got != id+":"+id+":" {
			t.Errorf("non-Git commit %q rendered as %q", id, got)
		}
	}
}

func TestAfterDeployOnlyChecksReferencedValues(t *testing.T) {
	task := Gsync{CommitInfo: repo.CommitInfo{Tag: "topic/$value"}}
	task.Project.Script.AfterDeploy.Mode = "cmd"
	task.Project.Script.AfterDeploy.Content = "echo ${PROJECT_ID}"
	files, err := task.AfterDeployScripts(model.ProjectServer{}, 0)
	if err != nil || len(files) != 1 || files[0].Content != "echo 0" {
		t.Fatalf("unchanged script = %+v, err = %v", files, err)
	}
	task.Project.Script.AfterDeploy.Content = "echo ${COMMIT_TAG}"
	if _, err := task.AfterDeployScripts(model.ProjectServer{}, 0); err == nil {
		t.Fatal("expected an error for an unsafe substitution outside shell mode")
	}
	task.Project.Script.AfterDeploy.Mode = ""
	windows := model.ProjectServer{Server: model.Server{OS: model.ServerOSWindows}}
	if _, err := task.AfterDeployScripts(windows, 0); err == nil {
		t.Fatal("Windows defaults to cmd, not a POSIX shell")
	}
}

func TestAfterDeployShellRefs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	info := repo.CommitInfo{Branch: "topic/it's-$HOME", Tag: "v1+\"${COMMIT_ID}$USER;"}
	const command = `printf '%s|%s|%s' "${COMMIT_BRANCH}" 'tag=${COMMIT_TAG}' "${PROJECT_BRANCH}"`
	for _, tt := range []struct {
		mode, content string
		count         int
	}{
		{"sh", command, 1},
		{"yaml", "steps:\n" + strings.Repeat("  - name: release-${COMMIT_TAG}\n    commands:\n      - "+command+"\n", 2), 2},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			gsync := Gsync{CommitInfo: info, Project: model.Project{Branch: "main/$HOME"}}
			gsync.Project.Script.AfterDeploy.Mode = tt.mode
			gsync.Project.Script.AfterDeploy.Content = tt.content
			files, err := gsync.AfterDeployScripts(model.ProjectServer{}, 0)
			if err != nil || len(files) != tt.count {
				t.Fatalf("got %d files, want %d, err = %v", len(files), tt.count, err)
			}
			for _, file := range files {
				if file.Step != nil && file.Step.Name != "release-"+info.Tag {
					t.Errorf("unexpected YAML step name %q", file.Step.Name)
				}
				cmd := exec.Command("/bin/sh", "-c", file.Content)
				cmd.Dir = t.TempDir()
				if out, err := cmd.CombinedOutput(); err != nil || string(out) != info.Branch+"|tag="+info.Tag+"|main/$HOME" {
					t.Errorf("%s output = %q, err = %v", file.Name, out, err)
				}
			}
		})
	}
}

func TestSwitchReleaseRendersOnlyHistoricalScript(t *testing.T) {
	server := model.ProjectServer{ServerID: 3, Server: model.Server{OS: model.ServerOSLinux}}
	task := Gsync{
		Project:        model.Project{ID: 7, Path: "/app/current", SymlinkPath: "/app/releases", LastPublishToken: "previous"},
		ProjectServers: model.ProjectServers{server},
		CommitInfo:     repo.CommitInfo{Commit: "abcdef1234", Branch: "origin/old", Tag: "v1"},
	}
	task.Project.Script.AfterDeploy.Content = "echo ${COMMIT_BRANCH} ${COMMIT_TAG} ${COMMIT_ID} ${SERVER_SERIAL_NUMBER}/${SERVER_TOTAL_NUMBER}"
	var commands, inputs []string
	job, err := task.prepareRollback(server, 1, func(command, input string) error {
		commands = append(commands, command)
		if input != "" {
			inputs = append(inputs, input)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = job(); err != nil || len(inputs) != 1 || inputs[0] != "echo origin/old v1 abcdef1234 1/1" {
		t.Fatalf("uploaded scripts = %q, err = %v", inputs, err)
	}
	if len(commands) != 4 || !strings.Contains(commands[1], "/app/releases/previous/goploy-after-deploy-p7-s3.sh") ||
		!strings.Contains(commands[2], "./releases/previous") || !strings.Contains(commands[2], "/app/current/goploy-after-deploy-p7-s3.sh") {
		t.Fatalf("unexpected rollback commands: %q", commands)
	}
}

func TestRollbackDockerfileNeedsHistoricalCheckout(t *testing.T) {
	task := Gsync{Project: model.Project{RepoType: model.RepoGit, LastPublishToken: "old"}, CommitInfo: repo.CommitInfo{Commit: "abcdef1234"}}
	task.Project.Script.AfterDeploy.Mode = "yaml"
	task.Project.Script.AfterDeploy.Content = `steps:
  - image: worker:${COMMIT_SHORT_ID}
    imageOptions:
      dockerfile: Dockerfile
    commands: ["echo ${COMMIT_ID}"]`
	_, err := task.prepareRollback(model.ProjectServer{}, 0, func(string, string) error {
		t.Fatal("a local image build must select the historical checkout before switching the release")
		return nil
	})
	if !errors.Is(err, ErrRebuildRequired) {
		t.Fatalf("expected a rebuild, got %v", err)
	}
}

func TestRollbackFailureDoesNotReplayScripts(t *testing.T) {
	task := Gsync{Project: model.Project{Path: "/app/current", SymlinkPath: "/app/releases", LastPublishToken: "old"}}
	task.Project.Script.AfterDeploy.Content = "echo ${COMMIT_ID}"
	failed := errors.New("script failed")
	job, err := task.prepareRollback(model.ProjectServer{}, 0, func(command, _ string) error {
		if strings.Contains(command, "bash ") {
			return failed
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := job(); !errors.Is(err, failed) || errors.Is(err, ErrRebuildRequired) {
		t.Fatalf("unexpected script failure: %v", err)
	}
}
