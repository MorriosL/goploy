// Copyright 2022 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package repo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/zhenorzz/goploy/config"
	"github.com/zhenorzz/goploy/internal/pkg"
)

type GitRepo struct{}

// Use NUL delimiters so punctuation in commit subjects and refs stays intact.
const gitLogFormat = "--pretty=format:%x00%H%x00%an%x00%at%x00%s%x00%d%x00"

func (GitRepo) CanRollback() bool {
	return true
}

func (GitRepo) Ping(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), repoProbeTimeout)
	defer cancel()
	git := pkg.GIT{}
	if err := git.LsRemote(ctx, "-h", url); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return errors.New(git.Err.String())
	}

	return nil
}

func (GitRepo) create(projectID int64, url string, branch string) error {
	srcPath := config.GetProjectPath(projectID)
	if _, err := os.Stat(srcPath); err == nil {
		return nil
	}

	if err := os.RemoveAll(srcPath); err != nil {
		log.Error(fmt.Sprintf("The project fail to remove, projectID:%d, error: %s", projectID, err.Error()))
		return err
	}
	git := pkg.GIT{}
	if err := git.Clone(url, srcPath); err != nil {
		log.Error(fmt.Sprintf("The project fail to initialize, projectID:%d, error:%s, detail:%s", projectID, err.Error(), git.Err.String()))
		return err
	}

	git.Dir = srcPath
	if err := git.Current(); err != nil {
		log.Error(fmt.Sprintf("The project fail to get current branch, projectID:%d, error:%s, detail:%s", projectID, err.Error(), git.Err.String()))
		return err
	}

	//currentBranch := pkg.ClearNewline(git.Output.String())
	//if branch != currentBranch {
	//	if err := git.Checkout("-b", branch, "origin/"+branch); err != nil {
	//		log.Error(fmt.Sprintf("The project fail to switch branch, projectID:%d, error:%s, detail:%s", projectID, err.Error(), git.Err.String()))
	//		_ = os.RemoveAll(srcPath)
	//		return err
	//	}
	//}
	log.Trace(fmt.Sprintf("The project success to initialize, projectID:%d", projectID))
	return nil
}

func (gitRepo GitRepo) Follow(projectID int64, target string, url string, branch string) error {
	if err := gitRepo.create(projectID, url, branch); err != nil {
		return err
	}
	git := pkg.GIT{Dir: config.GetProjectPath(projectID)}
	log.Trace("projectID: " + strconv.FormatInt(projectID, 10) + " git add .")
	if err := git.Add("."); err != nil {
		log.Error(err.Error() + ", detail: " + git.Err.String())
		return err
	}

	log.Trace("projectID: " + strconv.FormatInt(projectID, 10) + " git reset --hard")
	if err := git.Reset("--hard"); err != nil {
		log.Error(err.Error() + ", detail: " + git.Err.String())
		return err
	}

	// the length of commit id is 40
	if len(target) != 40 {
		log.Trace("projectID: " + strconv.FormatInt(projectID, 10) + " git fetch")
		if err := git.Fetch(); err != nil {
			log.Error(err.Error() + ", detail: " + git.Err.String())
			return err
		}
	}

	log.Trace("projectID: " + strconv.FormatInt(projectID, 10) + " git checkout -B goploy " + target)
	if err := git.Checkout("-B", "goploy", target); err != nil {
		log.Error(err.Error() + ", detail: " + git.Err.String())
		return err
	}
	return nil
}

func (GitRepo) RemoteBranchList(url string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), repoProbeTimeout)
	defer cancel()
	git := pkg.GIT{}
	if err := git.LsRemote(ctx, "-h", url); err != nil {
		return []string{}, err
	}

	var list []string
	for _, branchWithSha := range strings.Split(git.Output.String(), "\n") {
		if len(branchWithSha) != 0 {
			branchWithShaSlice := strings.Fields(branchWithSha)
			branchWithHead := branchWithShaSlice[len(branchWithShaSlice)-1]
			branchWithHeadSlice := strings.Split(branchWithHead, "/")
			list = append(list, branchWithHeadSlice[len(branchWithHeadSlice)-1])
		}
	}
	return list, nil
}

func (GitRepo) BranchList(projectID int64) ([]string, error) {
	git := pkg.GIT{Dir: config.GetProjectPath(projectID)}

	if err := git.Fetch(); err != nil {
		return []string{}, errors.New(err.Error() + " detail: " + git.Err.String())
	}

	if err := git.Branch("-r", "--sort=-committerdate"); err != nil {
		return []string{}, err
	}

	rawBranchList := strings.Split(git.Output.String(), "\n")

	var list []string
	for _, row := range rawBranchList {
		branch := strings.Trim(row, " ")
		if len(branch) != 0 {
			list = append(list, branch)
		}
	}
	return list, nil
}

func (GitRepo) CommitLog(projectID int64, rows int) ([]CommitInfo, error) {
	return readGitLog(&pkg.GIT{Dir: config.GetProjectPath(projectID)}, rows)
}

func (GitRepo) BranchLog(projectID int64, branch string, rows int) ([]CommitInfo, error) {
	return readGitLog(&pkg.GIT{Dir: config.GetProjectPath(projectID)}, rows, branch)
}

func (GitRepo) TagLog(projectID int64, rows int) ([]CommitInfo, error) {
	git := pkg.GIT{Dir: config.GetProjectPath(projectID)}
	if err := git.Add("."); err != nil {
		return []CommitInfo{}, err
	}

	if err := git.Reset("--hard"); err != nil {
		return []CommitInfo{}, err
	}

	if err := git.Tag("-l"); err != nil {
		return []CommitInfo{}, err
	}

	tags := strings.Fields(git.Output.String())
	if len(tags) < rows {
		rows = len(tags)
	}

	firstNTags := tags[:rows]
	for _, tag := range firstNTags {
		if err := git.Tag("-d", tag); err != nil {
			return []CommitInfo{}, err
		}
	}

	if err := git.Fetch("--prune", "--tags"); err != nil {
		return []CommitInfo{}, err
	}

	return readGitLog(&git, rows, "--tags", "--no-walk")
}

func readGitLog(git *pkg.GIT, rows int, args ...string) ([]CommitInfo, error) {
	// Keep %d independent of log.decorate and log.excludeDecoration.
	args = append(args, "--decorate=short", "--decorate-refs=refs/tags", "--stat", gitLogFormat, "-n", strconv.Itoa(rows))
	if err := git.Log(args...); err != nil {
		return []CommitInfo{}, err
	}
	return parseGITLog(git.Output.String()), nil
}

func parseGITLog(rawCommitLog string) []CommitInfo {
	// Each record contains five pretty-format fields followed by --stat output.
	fields := strings.Split(rawCommitLog, "\x00")[1:]
	commitList := make([]CommitInfo, 0, len(fields)/6)
	for ; len(fields) >= 6; fields = fields[6:] {
		timestamp, _ := strconv.ParseInt(fields[2], 10, 64)
		commitList = append(commitList, CommitInfo{
			Commit:    fields[0],
			Author:    fields[1],
			Timestamp: timestamp,
			Message:   fields[3],
			Tag:       extractTag(fields[4]),
			Diff:      strings.Trim(fields[5], "\n"),
		})
	}
	return commitList
}

func extractTag(raw string) string {
	raw = strings.TrimSuffix(strings.TrimPrefix(raw, " ("), ")")
	for _, ref := range strings.Split(raw, ", ") {
		if tag, ok := strings.CutPrefix(ref, "tag: "); ok {
			return tag
		}
	}
	return ""
}
