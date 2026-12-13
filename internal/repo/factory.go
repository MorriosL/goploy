// Copyright 2022 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package repo

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zhenorzz/goploy/internal/model"
)

type Repo interface {
	Ping(url string) error
	// Follow the repository code and update to latest
	Follow(projectID int64, target string, url string, branch string) error
	// RemoteBranchList list remote branches in the url
	RemoteBranchList(url string) ([]string, error)
	// BranchList list the local repository's branches
	BranchList(projectID int64) ([]string, error)
	// CommitLog list the local commit log
	CommitLog(projectID int64, rows int) ([]CommitInfo, error)
	// BranchLog list the local commit log from specific branch
	BranchLog(projectID int64, branch string, rows int) ([]CommitInfo, error)
	// TagLog list the local commit log from all tag
	TagLog(projectID int64, rows int) ([]CommitInfo, error)
	// CanRollback detect repo can rollback or not
	CanRollback() bool
}

type CommitInfo struct {
	Branch    string `json:"branch"`
	Commit    string `json:"commit"`
	Author    string `json:"author"`
	Timestamp int64  `json:"timestamp"`
	Message   string `json:"message"`
	Tag       string `json:"tag"`
	Diff      string `json:"diff"`
}

func GetRepo(repoType string) (Repo, error) {
	switch repoType {
	case model.RepoGit:
		return GitRepo{}, nil
	case model.RepoSVN:
		return SvnRepo{}, nil
	case model.RepoFTP:
		return FtpRepo{}, nil
	case model.RepoSFTP:
		return SftpRepo{}, nil
	case model.RepoEmpty:
		return EmptyRepo{}, nil
	}
	return nil, fmt.Errorf("wrong repo type passed")
}

// ReplaceVars also exposes the free-text fields used by local scripts.
func (c CommitInfo) ReplaceVars(script string) string {
	return c.replaceVars(script, "${COMMIT_AUTHOR}", c.Author, "${COMMIT_MESSAGE}", c.Message)
}

// ReplaceDeployVars leaves existing custom names for the project's normal
// replacement pass. NewReplacer uses the first match for a duplicate key.
func (c CommitInfo) ReplaceDeployVars(script string, custom ...model.ProjectScriptCustomVariable) string {
	var keep []string
	for _, variable := range custom {
		if strings.HasPrefix(variable.Name, "COMMIT_") {
			key := "${" + variable.Name + "}"
			keep = append(keep, key, key)
		}
	}
	return c.replaceVars(script, keep...)
}

func (c CommitInfo) replaceVars(script string, extra ...string) string {
	shortID := c.Commit[:min(len(c.Commit), 6)]
	pairs := append(extra,
		"${COMMIT_ID}", c.Commit,
		"${COMMIT_SHORT_ID}", shortID,
		"${COMMIT_TAG}", c.Tag,
		"${COMMIT_BRANCH}", c.Branch,
		"${COMMIT_TIMESTAMP}", strconv.FormatInt(c.Timestamp, 10),
	)
	return strings.NewReplacer(pairs...).Replace(script)
}
