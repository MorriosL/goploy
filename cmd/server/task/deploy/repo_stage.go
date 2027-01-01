package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/zhenorzz/goploy/cmd/server/ws"
	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/repo"
)

func (gsync *Gsync) repoStage() error {
	ws.Send(ws.Data{
		Type:    ws.TypeProject,
		Message: deployMessage{NamespaceID: gsync.Project.NamespaceID, ProjectID: gsync.Project.ID, ProjectName: gsync.Project.Name, State: Deploying, Message: "Repo follow"},
	})
	gsync.PublishTrace.Type = model.Pull
	gsync.PublishTrace.InsertTime = time.Now().Format(time.DateTime)
	r, err := repo.GetRepo(gsync.Project.RepoType)
	if err == nil {
		err = gsync.follow(r)
	}
	if err != nil {
		gsync.PublishTrace.Detail = err.Error()
		gsync.PublishTrace.State = model.Fail
		if _, err := gsync.PublishTrace.AddRow(); err != nil {
			log.Errorf(projectLogFormat, gsync.Project.ID, err)
		}
		return err
	}

	ext, _ := json.Marshal(gsync.CommitInfo)
	gsync.PublishTrace.Ext = string(ext)
	gsync.PublishTrace.State = model.Success
	if _, err := gsync.PublishTrace.AddRow(); err != nil {
		log.Errorf(projectLogFormat, gsync.Project.ID, err)
	}
	return nil
}

func (gsync *Gsync) follow(r repo.Repo) error {
	project := gsync.Project
	target, branch := gsync.CommitID, gsync.Branch
	if target == "" || branch == "" {
		branch = "origin/" + project.Branch
	}
	if target == "" {
		target = branch
	}
	if err := r.Follow(project.ID, target, project.URL, project.Branch); err != nil {
		return err
	}
	commits, err := r.CommitLog(project.ID, 1)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		return errors.New("repository returned no commit information")
	}

	info := commits[0]
	info.Branch = branch
	// Tags can move after publication. Keep the recorded value, including
	// an empty tag, when rebuilding the same revision.
	if history := gsync.CommitInfo; history.Commit != "" {
		if history.Commit != info.Commit && !(project.RepoType == model.RepoGit && strings.HasPrefix(info.Commit, history.Commit)) {
			return fmt.Errorf("expected revision %s, checked out %s", history.Commit, info.Commit)
		}
		// An older trace without a branch must not inherit today's project setting.
		info.Branch = gsync.Branch
		info.Tag = history.Tag
		if history.Timestamp != 0 {
			info.Timestamp = history.Timestamp
		}
	}
	gsync.CommitInfo = info
	return nil
}
