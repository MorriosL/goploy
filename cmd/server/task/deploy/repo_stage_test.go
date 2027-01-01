// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"testing"

	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/repo"
)

type recordedRepo struct {
	repo.Repo
	target  string
	commits []repo.CommitInfo
}

func (r *recordedRepo) Follow(_ int64, target, _, _ string) error {
	r.target = target
	return nil
}

func (r *recordedRepo) CommitLog(_ int64, _ int) ([]repo.CommitInfo, error) {
	return r.commits, nil
}

func TestFollowCommitInfo(t *testing.T) {
	current := repo.CommitInfo{Commit: "abcdef1234", Timestamp: 1700000000, Tag: "new"}
	for _, tt := range []struct {
		name, repoType, id, branch string
		history                    repo.CommitInfo
		target, want               string
	}{
		{"default", "", "", "", repo.CommitInfo{}, "origin/main", "origin/main:new:1700000000"},
		{"selected", "", current.Commit, "origin/release", repo.CommitInfo{}, current.Commit, "origin/release:new:1700000000"},
		{"rebuild", "", current.Commit, "origin/release", repo.CommitInfo{Commit: current.Commit, Tag: "old", Timestamp: 1600000000}, current.Commit, "origin/release:old:1600000000"},
		{"git short hash prefix", model.RepoGit, "abcdef", "origin/release", repo.CommitInfo{Commit: "abcdef", Tag: "old", Timestamp: 1600000000}, "abcdef", "origin/release:old:1600000000"},
		{"legacy unknown branch", "", current.Commit, "", repo.CommitInfo{Commit: current.Commit}, current.Commit, "::1700000000"},
		{"historically untagged", "", current.Commit, "origin/release", repo.CommitInfo{Commit: current.Commit}, current.Commit, "origin/release::1700000000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &recordedRepo{commits: []repo.CommitInfo{current}}
			task := Gsync{Project: model.Project{Branch: "main", RepoType: tt.repoType}, CommitID: tt.id, Branch: tt.branch, CommitInfo: tt.history}
			if err := task.follow(r); err != nil {
				t.Fatal(err)
			}
			const vars = "${COMMIT_BRANCH}:${COMMIT_TAG}:${COMMIT_TIMESTAMP}"
			if got := task.CommitInfo.ReplaceVars(vars); r.target != tt.target || got != tt.want {
				t.Fatalf("target = %q, commit variables = %q", r.target, got)
			}
		})
	}
	history := Gsync{CommitID: "older", CommitInfo: repo.CommitInfo{Commit: "older"}}
	if err := history.follow(&recordedRepo{commits: []repo.CommitInfo{current}}); err == nil {
		t.Fatal("expected an error when the checkout differs from the saved release")
	}
	if err := (&Gsync{}).follow(&recordedRepo{}); err == nil {
		t.Fatal("expected an error for an empty commit log")
	}
}
