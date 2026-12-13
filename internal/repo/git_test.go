// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zhenorzz/goploy/internal/pkg"
)

func TestExtractTag(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"", ""},
		{" (HEAD -> goploy, origin/main)", ""},
		{" (tag: v1.0)", "v1.0"},
		{" (HEAD -> goploy, tag: v2, tag: v1, origin/main)", "v2"},
		{" (tag: release/v1,rc1+build(2))", "release/v1,rc1+build(2)"},
	} {
		if got := extractTag(tt.raw); got != tt.want {
			t.Errorf("extractTag(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestParseGITLog(t *testing.T) {
	raw := strings.Join([]string{
		"", "abc1234", "A`B", "1700000001", "fix `start`", " (HEAD -> goploy, tag: v`2`)",
		"\n README | 1 +\n 1 file changed, 1 insertion(+)\n\n",
		"def5678", "Alice", "1700000000", "initial", "", "",
	}, "\x00")
	want := []CommitInfo{
		{Commit: "abc1234", Author: "A`B", Timestamp: 1700000001, Message: "fix `start`", Tag: "v`2`", Diff: " README | 1 +\n 1 file changed, 1 insertion(+)"},
		{Commit: "def5678", Author: "Alice", Timestamp: 1700000000, Message: "initial"},
	}
	for _, suffix := range []string{"", "\x00truncated\x00author"} {
		if got := parseGITLog(raw + suffix); !slices.Equal(got, want) {
			t.Errorf("parseGITLog() = %+v, want %+v", got, want)
		}
	}
}

func TestGitLogShortTag(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}
	git := pkg.GIT{Dir: t.TempDir()}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_DIR", filepath.Join(git.Dir, ".git"))
	t.Setenv("GIT_WORK_TREE", git.Dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(git.Dir, ".git", "index"))
	for _, args := range [][]string{
		{"init", "--template="},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "release"},
		{"tag", "release/v1"},
		{"config", "log.decorate", "full"},
		{"config", "log.excludeDecoration", "refs/tags/*"},
	} {
		if err := git.Run(args[0], args[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{nil, {"HEAD"}, {"--tags", "--no-walk"}} {
		commits, err := readGitLog(&git, 1, args...)
		if err != nil || len(commits) != 1 || commits[0].Tag != "release/v1" {
			t.Errorf("git log %v: commits = %+v, err = %v", args, commits, err)
		}
	}
}
