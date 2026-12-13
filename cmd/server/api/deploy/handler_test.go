// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"testing"

	"github.com/zhenorzz/goploy/internal/model"
)

func TestRebuildTaskUsesTargetRelease(t *testing.T) {
	project := model.Project{Branch: "main", SymlinkPath: "/releases", LastPublishToken: "current"}
	project.Script.AfterDeploy.Content = "current script"
	servers := model.ProjectServers{{ServerID: 5, Server: model.Server{IP: "192.0.2.1"}}}
	traces := model.PublishTraces{
		{Token: "old", Type: model.Queue, State: model.Success, Ext: `{"script":{
			"afterDeploy":{"content":"${PROJECT_BRANCH} ${COMMIT_BRANCH} ${COMMIT_SHORT_ID} ${COMMIT_TAG} ${COMMIT_TIMESTAMP} ${PROJECT_SYMLINK_PATH} ${MODE}"},
			"customVariables":[{"name":"MODE","value":"old-value"}]}}`},
		{Token: "old", Type: model.Pull, State: model.Success, Ext: `{"commit":"abcdef1234","branch":"origin/stable","tag":" v1","timestamp":1712345678}`},
		{Token: "old", Type: model.Deploy, State: model.Success, Ext: `{"command":"rsync 192.0.2.1"}`},
	}
	task, symlink, err := rebuildTask(project, servers, traces)
	if err != nil || !symlink {
		t.Fatalf("expected symlink rollback, got %v, %v", symlink, err)
	}
	files, err := task.AfterDeployScripts(servers[0], 0)
	if err != nil || len(files) != 1 || files[0].Content != "main origin/stable abcdef v1 1712345678 /releases/old old-value" {
		t.Fatalf("rollback files = %+v, err = %v", files, err)
	}

	traces[2].Ext = `{"serverId":5,"command":"sftp"}`
	if _, symlink, err := rebuildTask(project, servers, traces); err != nil || !symlink {
		t.Fatalf("SFTP trace did not match the bound server: %v", err)
	}

	// An earlier failure in the result set must not hide the target Pull.
	failed := model.PublishTraces{{Token: "old", Type: model.AfterDeploy, State: model.Fail}}
	rebuild, symlink, err := rebuildTask(project, servers, append(failed, traces...))
	if err != nil || symlink || rebuild.CommitID != "abcdef1234" || rebuild.Branch != "origin/stable" || rebuild.CommitInfo != task.CommitInfo {
		t.Fatalf("rebuild commit = %+v, symlink = %v, err = %v", rebuild.CommitInfo, symlink, err)
	}
}

func TestRebuildTaskLegacyPull(t *testing.T) {
	for _, ext := range []string{"", "{}", `{"commit":"r42"}`, `{"tag":"HEAD -> goploy, origin/main"}`} {
		traces := model.PublishTraces{{Token: "old", Type: model.Pull, State: model.Success, Ext: ext}}
		task, _, err := rebuildTask(model.Project{}, nil, traces)
		if err != nil || task.CommitInfo.Tag != "" {
			t.Errorf("legacy pull %q: commit = %+v, err = %v", ext, task.CommitInfo, err)
		}
	}
}
