// Copyright 2022 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"bytes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/pkg/sftp"
	log "github.com/sirupsen/logrus"
	"github.com/zhenorzz/goploy/cmd/server/api"
	"github.com/zhenorzz/goploy/cmd/server/api/middleware"
	"github.com/zhenorzz/goploy/cmd/server/task/deploy"
	"github.com/zhenorzz/goploy/config"
	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/pkg"
	"github.com/zhenorzz/goploy/internal/repo"
	"github.com/zhenorzz/goploy/internal/server"
	"github.com/zhenorzz/goploy/internal/server/response"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

type Deploy api.API

func (d Deploy) Handler() []server.Route {
	return []server.Route{
		server.NewRoute("/deploy/getList", http.MethodGet, d.GetList).Permissions(config.ShowDeployPage),
		server.NewRoute("/deploy/getPublishTrace", http.MethodGet, d.GetPublishTrace).Permissions(config.DeployDetail),
		server.NewRoute("/deploy/getPublishProgress", http.MethodGet, d.GetPublishProgress).Permissions(config.DeployProject),
		server.NewRoute("/deploy/getPublishTraceDetail", http.MethodGet, d.GetPublishTraceDetail).Permissions(config.DeployDetail),
		server.NewRoute("/deploy/getPreview", http.MethodGet, d.GetPreview).Permissions(config.DeployDetail),
		server.NewRoute("/deploy/review", http.MethodPut, d.Review).Permissions(config.DeployReview).LogFunc(middleware.AddOPLog),
		server.NewRoute("/deploy/resetState", http.MethodPut, d.ResetState).Permissions(config.DeployResetState).LogFunc(middleware.AddOPLog),
		server.NewRoute("/deploy/publish", http.MethodPost, d.Publish).Permissions(config.DeployProject).Middleware(middleware.HasProjectPermission).LogFunc(middleware.AddOPLog),
		server.NewRoute("/deploy/rebuild", http.MethodPost, d.Rebuild).Permissions(config.DeployRollback).Middleware(middleware.HasProjectPermission).LogFunc(middleware.AddOPLog),
		server.NewRoute("/deploy/greyPublish", http.MethodPost, d.GreyPublish).Permissions(config.GreyDeploy).Middleware(middleware.HasProjectPermission).LogFunc(middleware.AddOPLog),
		server.NewWhiteRoute("/deploy/webhook", http.MethodPost, d.Webhook).Middleware(middleware.FilterEvent),
		server.NewWhiteRoute("/deploy/callback", http.MethodGet, d.Callback),
		server.NewRoute("/deploy/fileCompare", http.MethodPost, d.FileCompare).Permissions(config.FileCompare),
		server.NewRoute("/deploy/fileDiff", http.MethodPost, d.FileDiff).Permissions(config.FileCompare),
		server.NewRoute("/deploy/manageProcess", http.MethodPost, d.ManageProcess).Permissions(config.ProcessManager).LogFunc(middleware.AddOPLog),
	}
}

// GetList lists all existing projects
// @Summary List deploy projects
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Success 200 {object} response.JSON{data=deploy.GetList.RespData}
// @Router /deploy/getList [get]
func (Deploy) GetList(gp *server.Goploy) server.Response {
	var projects model.Projects
	var err error
	if _, ok := gp.Namespace.PermissionIDs[config.GetAllDeployList]; ok {
		projects, err = model.Project{NamespaceID: gp.Namespace.ID}.GetDeployList()
	} else {
		projects, err = model.Project{NamespaceID: gp.Namespace.ID, UserID: gp.UserInfo.ID}.GetDeployList()
	}
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	type RespData struct {
		List model.Projects `json:"list"`
	}
	return response.JSON{
		Data: RespData{List: projects},
	}
}

// GetPreview lists all deployed preview
// @Summary List all deployed preview
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request query deploy.GetPreview.ReqData true "query params"
// @Success 200 {object} response.JSON{data=deploy.GetPreview.RespData}
// @Router /deploy/getPreview [get]
func (Deploy) GetPreview(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectID  int64  `schema:"projectId" validate:"gt=0"`
		UserID     int64  `schema:"userId"`
		State      int    `schema:"state"`
		CommitDate string `schema:"commitDate"`
		DeployDate string `schema:"deployDate"`
		Branch     string `schema:"branch"`
		Commit     string `schema:"commit"`
		Filename   string `schema:"filename"`
		Token      string `schema:"token"`
		model.Pagination
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	commitDate := strings.Split(reqData.CommitDate, ",")
	for i, date := range commitDate {
		tm2, _ := time.Parse("2006-01-02 15:04:05", date)
		commitDate[i] = strconv.FormatInt(tm2.Unix(), 10)
	}
	gitTraceList, pagination, err := model.PublishTrace{
		Token:       reqData.Token,
		ProjectID:   reqData.ProjectID,
		PublisherID: reqData.UserID,
		State:       reqData.State,
	}.GetPreview(
		reqData.Branch,
		reqData.Commit,
		reqData.Filename,
		commitDate,
		strings.Split(reqData.DeployDate, ","),
		reqData.Pagination,
	)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	type RespData struct {
		GitTraceList model.PublishTraces `json:"list"`
		Pagination   model.Pagination    `json:"pagination"`
	}
	return response.JSON{
		Data: RespData{GitTraceList: gitTraceList, Pagination: pagination},
	}
}

// GetPublishTrace shows a publishing trace
// @Summary Show a publishing trace
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param lastPublishToken query string true "last publish token"
// @Success 200 {object} response.JSON{data=deploy.GetPublishTrace.RespData}
// @Router /deploy/getPublishTrace [get]
func (Deploy) GetPublishTrace(gp *server.Goploy) server.Response {
	lastPublishToken := gp.URLQuery.Get("lastPublishToken")
	publishTraceList, err := model.PublishTrace{Token: lastPublishToken, NamespaceID: gp.Namespace.ID}.GetListByTokenInNamespace()
	if errors.Is(err, sql.ErrNoRows) {
		return response.JSON{Code: response.Error, Message: "No deploy record"}
	} else if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	type RespData struct {
		PublishTraceList model.PublishTraces `json:"list"`
	}
	return response.JSON{
		Data: RespData{PublishTraceList: publishTraceList},
	}
}

// GetPublishProgress shows the progress of the publishing project
// @Summary Show the progress of the publishing project
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param lastPublishToken query string true "last publish token"
// @Success 200 {object} response.JSON{data=deploy.GetPublishProgress.RespData}
// @Router /deploy/getPublishProgress [get]
func (Deploy) GetPublishProgress(gp *server.Goploy) server.Response {
	lastPublishToken := gp.URLQuery.Get("lastPublishToken")
	publishTraceList, err := model.PublishTrace{Token: lastPublishToken, NamespaceID: gp.Namespace.ID}.GetListByTokenInNamespace()
	if errors.Is(err, sql.ErrNoRows) {
		return response.JSON{Code: response.Error, Message: "No deploy record"}
	} else if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	state := 1
	message := ""
	stage := ""
	for _, trace := range publishTraceList {

		switch trace.Type {
		case model.Queue:
			stage = "Enqueue"
		case model.BeforePull:
			stage = "Before Pull"
		case model.Pull:
			stage = "Pull"
		case model.AfterPull:
			stage = "After Pull"
		case model.BeforeDeploy:
			stage = "Before Pull"
		case model.Deploy:
			stage = "Deploy"
		case model.AfterDeploy:
			stage = "After Deploy"
		case model.DeployFinish:
			stage = "Deploy Finish"
		case model.PublishFinish:
			stage = "Publish Finish"
			state = 2
		}

		if trace.State == model.Fail {
			state = 0
			message = "Encountered an error in " + stage
			break
		}

	}
	type RespData struct {
		State   int    `json:"state"`
		Stage   string `json:"stage"`
		Message string `json:"message"`
	}
	return response.JSON{
		Data: RespData{State: state, Stage: stage, Message: message},
	}
}

// GetPublishTraceDetail shows a publishing trace detail
// @Summary Show a publishing trace detail
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param id path int true "publish trace id"
// @Success 200 {object} response.JSON{data=deploy.GetPublishTraceDetail.RespData}
// @Router /deploy/getPublishTraceDetail [get]
func (Deploy) GetPublishTraceDetail(gp *server.Goploy) server.Response {
	id, err := strconv.ParseInt(gp.URLQuery.Get("id"), 10, 64)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	detail, err := model.PublishTrace{ID: id, NamespaceID: gp.Namespace.ID}.GetDetailInNamespace()
	if errors.Is(err, sql.ErrNoRows) {
		return response.JSON{Code: response.Error, Message: "No deploy record"}
	} else if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	type RespData struct {
		Detail string `json:"detail"`
	}
	return response.JSON{
		Data: RespData{Detail: detail},
	}
}

// ResetState resets the project deploy state
// @Summary Resets the project deploy state
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.ResetState.ReqData true "body params"
// @Success 200 {object} response.JSON
// @Router /deploy/resetState [put]
func (Deploy) ResetState(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectID int64 `json:"projectId" validate:"required,gt=0"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if _, err := (model.Project{ID: reqData.ProjectID, NamespaceID: gp.Namespace.ID}).GetNamespaceData(); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	if err := (model.Project{ID: reqData.ProjectID}).ResetState(); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	return response.JSON{}
}

// FileCompare compare the repository file with the server
// @Summary Compare the repository file with the server
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.FileCompare.ReqData true "body params"
// @Success 200 {object} response.JSON{data=deploy.FileCompare.FileCompareData}
// @Router /deploy/fileCompare [post]
func (Deploy) FileCompare(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectID int64  `json:"projectId" validate:"required,gt=0"`
		FilePath  string `json:"filePath" validate:"required"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	project, err := model.Project{ID: reqData.ProjectID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	srcPath, _, err := pkg.ResolvePath(config.GetProjectPath(project.ID), reqData.FilePath)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	file, err := os.Open(srcPath)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer file.Close()
	hash := md5.New()
	_, _ = io.Copy(hash, file)
	srcMD5 := hex.EncodeToString(hash.Sum(nil))
	projectServers, err := model.ProjectServer{ProjectID: reqData.ProjectID}.GetBindServerListByProjectID()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if len(projectServers) == 0 {
		return response.JSON{Code: response.Error, Message: "project have no projectServer"}
	}

	type FileCompareData struct {
		ServerName string `json:"serverName"`
		ServerIP   string `json:"serverIP"`
		ServerID   int64  `json:"serverId"`
		Status     string `json:"status"`
		IsModified bool   `json:"isModified"`
	}
	var fileCompareList []FileCompareData
	ch := make(chan FileCompareData, len(projectServers))

	distPath := path.Join(project.Path, reqData.FilePath)
	for _, projectServer := range projectServers {
		go func(projectServer model.ProjectServer) {
			fileCompare := FileCompareData{projectServer.Server.Name, projectServer.Server.IP, projectServer.ServerID, "no change", false}
			client, err := projectServer.ToSSHConfig().Dial()
			if err != nil {
				fileCompare.Status = "client error"
				ch <- fileCompare
				return
			}
			defer client.Close()

			//此时获取了sshClient，下面使用sshClient构建sftpClient
			sftpClient, err := sftp.NewClient(client)
			if err != nil {
				fileCompare.Status = "sftp error"
				ch <- fileCompare
				return
			}
			defer sftpClient.Close()
			file, err := sftpClient.Open(distPath)
			if err != nil {
				fileCompare.Status = "remote file not exists"
				ch <- fileCompare
				return
			}
			defer file.Close()
			hash := md5.New()
			_, _ = io.Copy(hash, file)
			distMD5 := hex.EncodeToString(hash.Sum(nil))
			if srcMD5 != distMD5 {
				fileCompare.Status = "modified"
				fileCompare.IsModified = true
				ch <- fileCompare
				return
			}
			ch <- fileCompare
		}(projectServer)
	}

	for i := 0; i < len(projectServers); i++ {
		fileCompareList = append(fileCompareList, <-ch)
	}
	close(ch)
	return response.JSON{Data: fileCompareList}
}

// FileDiff shows the different between the repository file and the server
// @Summary Show the different between the repository file and the server
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.FileDiff.ReqData true "body params"
// @Success 200 {object} response.JSON{data=deploy.FileDiff.RespData}
// @Router /deploy/fileDiff [post]
func (Deploy) FileDiff(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectID int64  `json:"projectId" validate:"required,gt=0"`
		ServerID  int64  `json:"serverId" validate:"required,gt=0"`
		FilePath  string `json:"filePath" validate:"required"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	project, err := model.Project{ID: reqData.ProjectID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	srcPath, _, err := pkg.ResolvePath(config.GetProjectPath(project.ID), reqData.FilePath)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	srcText, err := os.ReadFile(srcPath)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	srv, err := model.Server{ID: reqData.ServerID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	client, err := srv.ToSSHConfig().Dial()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer client.Close()

	//此时获取了sshClient，下面使用sshClient构建sftpClient
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer sftpClient.Close()

	distFile, err := sftpClient.Open(path.Join(project.Path, reqData.FilePath))
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer distFile.Close()
	distText, err := io.ReadAll(distFile)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	type RespData struct {
		SrcText  string `json:"srcText"`
		DistText string `json:"distText"`
	}
	return response.JSON{Data: RespData{SrcText: string(srcText), DistText: string(distText)}}
}

// ManageProcess manage the server process
// @Summary Manage the server process
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.ManageProcess.ReqData true "body params"
// @Success 200 {object} response.JSON{data=deploy.ManageProcess.RespData}
// @Router /deploy/manageProcess [post]
func (Deploy) ManageProcess(gp *server.Goploy) server.Response {
	startTime := time.Now().Format(time.DateTime)
	type ReqData struct {
		ServerID         int64  `json:"serverId" validate:"required,gt=0"`
		ProjectProcessID int64  `json:"projectProcessId" validate:"required,gt=0"`
		Command          string `json:"command" validate:"required"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	projectProcess, err := model.ProjectProcess{ID: reqData.ProjectProcessID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	project, err := (model.Project{ID: projectProcess.ProjectID, NamespaceID: gp.Namespace.ID}).GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	srv, err := (model.Server{ID: reqData.ServerID, NamespaceID: gp.Namespace.ID}).GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	script := ""
	switch reqData.Command {
	case "status":
		script = projectProcess.Status
	case "start":
		script = projectProcess.Start
	case "stop":
		script = projectProcess.Stop
	case "restart":
		script = projectProcess.Restart
	default:
		return response.JSON{Code: response.Error, Message: "Command error"}
	}
	if script == "" {
		return response.JSON{Code: response.Error, Message: "Command empty"}
	}

	script = project.ReplaceVars(script)

	client, err := srv.ToSSHConfig().Dial()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	defer session.Close()

	var sshOutbuf, sshErrbuf bytes.Buffer
	session.Stdout = &sshOutbuf
	session.Stderr = &sshErrbuf
	err = session.Run(script)
	log.Trace(fmt.Sprintf("%s exec cmd %s, result %t, stdout: %s, stderr: %s", gp.UserInfo.Name, script, err == nil, sshOutbuf.String(), sshErrbuf.String()))
	type RespData struct {
		ExecRes   bool   `json:"execRes"`
		Stdout    string `json:"stdout"`
		Stderr    string `json:"stderr"`
		StartTime string `json:"startTime"`
		EndTime   string `json:"endTime"`
	}
	return response.JSON{
		Data: RespData{
			ExecRes:   err == nil,
			Stdout:    sshOutbuf.String(),
			Stderr:    sshErrbuf.String(),
			StartTime: startTime,
			EndTime:   time.Now().Format(time.DateTime),
		},
	}
}

// Publish publishes the project
// @Summary Publish the project
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.Publish.ReqData true "body params"
// @Success 200 {object} response.JSON{data=deploy.Publish.RespData}
// @Router /deploy/publish [post]
func (Deploy) Publish(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectID       int64                               `json:"projectId" validate:"required,gt=0"`
		Commit          string                              `json:"commit"`
		Branch          string                              `json:"branch"`
		ServerIDs       []int64                             `json:"serverIds"`
		CustomVariables []model.ProjectScriptCustomVariable `json:"customVariables"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	project, err := model.Project{ID: reqData.ProjectID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	token := ""
	if project.DeployState == model.ProjectNotDeploy {
		token, err = projectDeploy(gp, project, "", "", reqData.ServerIDs, reqData.CustomVariables)
	} else if project.Review == model.Enable {
		err = projectReview(gp, project, reqData.Commit, reqData.Branch)
	} else {
		token, err = projectDeploy(gp, project, reqData.Commit, reqData.Branch, reqData.ServerIDs, reqData.CustomVariables)
	}
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	type RespData struct {
		Token string `json:"token"`
	}
	return response.JSON{Data: RespData{Token: token}}
}

// Rebuild rollback the project
// @Summary Rollback the project
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.Publish.ReqData true "body params"
// @Success 200 {object} response.JSON
// @Router /deploy/rebuild [post]
func (Deploy) Rebuild(gp *server.Goploy) server.Response {
	type ReqData struct {
		Token string `json:"token" validate:"required"`
	}
	type RespData struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}

	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	publishTraceList, err := model.PublishTrace{Token: reqData.Token, NamespaceID: gp.Namespace.ID}.GetListByTokenInNamespace()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	projectID := publishTraceList[0].ProjectID
	project, err := model.Project{ID: projectID}.GetData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	projectServers, err := model.ProjectServer{ProjectID: projectID}.GetBindServerListByProjectID()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	task, canRollback, err := rebuildTask(project, projectServers, publishTraceList)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	task.UserInfo = gp.UserInfo
	task.Project.PublisherID = gp.UserInfo.ID
	task.Project.PublisherName = gp.UserInfo.Name
	if canRollback {
		err = task.Rollback()
		if err == nil {
			task.Project.DeployState = model.ProjectSuccess
			_ = model.PublishTrace{
				Token:      task.Project.LastPublishToken,
				UpdateTime: time.Now().Format("20060102150405"),
			}.EditUpdateTimeByToken()
			if err := task.Project.Publish(); err != nil {
				return response.JSON{Code: response.Error, Message: err.Error()}
			}
			return response.JSON{Data: RespData{Type: "symlink", Token: task.Project.LastPublishToken}}
		}
		log.Errorf("projectID: %d rollback error: %s", project.ID, err)
		if !errors.Is(err, deploy.ErrRebuildRequired) {
			return response.JSON{Code: response.Error, Message: "rollback failed, check the server log"}
		}
	}

	repoEntity, err := repo.GetRepo(project.RepoType)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	if !repoEntity.CanRollback() {
		return response.JSON{Code: response.Error, Message: fmt.Sprintf("cannot rebuild %s repo without a usable saved release", project.RepoType)}
	}

	// Retrying a failed pull can still follow the configured branch. Never
	// substitute its current head for a previously deployed revision.
	if task.CommitID == "" {
		for _, trace := range publishTraceList {
			if trace.Type == model.Deploy {
				return response.JSON{Code: response.Error, Message: "cannot rebuild release without a recorded commit ID"}
			}
		}
	}

	task.Project.DeployState = model.ProjectDeploying
	task.Project.LastPublishToken = uuid.New().String()
	if err := task.Project.Publish(); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	deploy.AddTask(task)
	return response.JSON{Data: RespData{Type: "publish", Token: task.Project.LastPublishToken}}
}

func rebuildTask(project model.Project, servers model.ProjectServers, traces model.PublishTraces) (deploy.Gsync, bool, error) {
	task := deploy.Gsync{Project: project, ProjectServers: servers}
	task.Project.LastPublishToken = traces[0].Token
	canRollback := project.SymlinkPath != "" && len(servers) != 0
	deployed := make(map[int64]bool)
	for _, trace := range traces {
		if trace.State == model.Fail {
			canRollback = false
			continue
		}
		switch trace.Type {
		case model.Queue:
			if trace.Ext != "" {
				var queue model.PublishTraceQueueExt
				if err := json.Unmarshal([]byte(trace.Ext), &queue); err != nil {
					return task, false, err
				}
				task.Project.Script = queue.Script
			}
		case model.Pull:
			if trace.Ext != "" {
				if err := json.Unmarshal([]byte(trace.Ext), &task.CommitInfo); err != nil {
					return task, false, err
				}
				// Older Git traces stored a leading space or the full HEAD
				// decoration when no tag was present.
				tag := strings.TrimSpace(task.CommitInfo.Tag)
				if strings.HasPrefix(tag, "HEAD -> ") || strings.Contains(tag, ", ") {
					tag = ""
				}
				task.CommitInfo.Tag = tag
				task.CommitID = task.CommitInfo.Commit
				task.Branch = task.CommitInfo.Branch
			}
		case model.Deploy:
			// SFTP traces may have no address in the command. Older
			// releases only stored the command, so keep the IP fallback.
			var ext struct {
				ServerID int64 `json:"serverId"`
			}
			if json.Unmarshal([]byte(trace.Ext), &ext) == nil && ext.ServerID != 0 {
				deployed[ext.ServerID] = true
				continue
			}
			for _, server := range servers {
				if server.Server.IP != "" && strings.Contains(trace.Ext, server.Server.IP) {
					deployed[server.ServerID] = true
					break
				}
			}
		}
	}
	for _, server := range servers {
		if !deployed[server.ServerID] {
			canRollback = false
		}
	}
	return task, canRollback && len(deployed) == len(servers), nil
}

// GreyPublish publishes the project on the selected servers
// @Summary Publish the project on the selected servers
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.GreyPublish.ReqData true "body params"
// @Success 200 {object} response.JSON
// @Router /deploy/greyPublish [post]
func (d Deploy) GreyPublish(gp *server.Goploy) server.Response {
	return d.Publish(gp)
}

// Review reviews the project
// @Summary Review the project
// @Tags Deploy
// @Produce json
// @Security ApiKeyHeader || ApiKeyQueryParam || NamespaceHeader || NamespaceQueryParam
// @Param request body deploy.Review.ReqData true "body params"
// @Success 200 {object} response.JSON
// @Router /deploy/review [put]
func (Deploy) Review(gp *server.Goploy) server.Response {
	type ReqData struct {
		ProjectReviewID int64 `json:"projectReviewId" validate:"required,gt=0"`
		State           uint8 `json:"state" validate:"required,gt=0"`
	}

	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	projectReviewModel := model.ProjectReview{
		ID:          reqData.ProjectReviewID,
		NamespaceID: gp.Namespace.ID,
		State:       reqData.State,
		Editor:      gp.UserInfo.Name,
		EditorID:    gp.UserInfo.ID,
	}
	pr, err := projectReviewModel.GetNamespaceData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if pr.State != model.PENDING {
		return response.JSON{Code: response.Error, Message: "Project review state is invalid"}
	}

	if reqData.State == model.APPROVE {
		project, err := model.Project{ID: pr.ProjectID, NamespaceID: gp.Namespace.ID}.GetNamespaceData()
		if err != nil {
			return response.JSON{Code: response.Error, Message: err.Error()}
		}
		if _, err := projectDeploy(gp, project, pr.CommitID, pr.Branch, nil, nil); err != nil {
			return response.JSON{Code: response.Error, Message: err.Error()}
		}
	}

	if err = projectReviewModel.EditRow(); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	return response.JSON{}
}

func (Deploy) Webhook(gp *server.Goploy) server.Response {
	projectID, err := strconv.ParseInt(gp.URLQuery.Get("project_id"), 10, 64)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	type ReqData struct {
		Ref string `json:"ref" validate:"required"`
	}
	var reqData ReqData
	if err := gp.Decode(&reqData); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	project, err := model.Project{ID: projectID}.GetData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if project.State != model.Disable {
		return response.JSON{Code: response.Deny, Message: "Project is disabled"}
	}

	if project.AutoDeploy != model.ProjectWebhookDeploy {
		return response.JSON{Code: response.Deny, Message: "Webhook auto deploy turn off, go to project setting turn on"}
	}

	branch := ""
	if project.RepoType == model.RepoSVN {
		branch = reqData.Ref
	} else {
		branch = strings.Split(reqData.Ref, "/")[2]
	}

	if project.Branch != branch {
		return response.JSON{Code: response.Deny, Message: "Receive branch:" + branch + " push event, not equal to current branch"}
	}

	gp.UserInfo, err = model.User{ID: 1}.GetData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	projectServers, err := model.ProjectServer{ProjectID: project.ID}.GetBindServerListByProjectID()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	project.PublisherID = gp.UserInfo.ID
	project.PublisherName = "webhook"
	project.DeployState = model.ProjectDeploying
	project.LastPublishToken = uuid.New().String()
	err = project.Publish()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	deploy.AddTask(deploy.Gsync{
		UserInfo:       gp.UserInfo,
		Project:        project,
		ProjectServers: projectServers,
	})
	return response.JSON{Message: "receive push signal"}
}

func (Deploy) Callback(gp *server.Goploy) server.Response {
	projectReviewID, err := strconv.ParseInt(gp.URLQuery.Get("project_review_id"), 10, 64)
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	projectReviewModel := model.ProjectReview{
		ID:       projectReviewID,
		State:    model.APPROVE,
		Editor:   "admin",
		EditorID: 1,
	}
	pr, err := projectReviewModel.GetData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if pr.State != model.PENDING {
		return response.JSON{Code: response.Error, Message: "Project review state is invalid"}
	}

	project, err := model.Project{ID: pr.ProjectID}.GetData()
	if err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}
	if _, err := projectDeploy(gp, project, pr.CommitID, pr.Branch, nil, nil); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	if err = projectReviewModel.EditRow(); err != nil {
		return response.JSON{Code: response.Error, Message: err.Error()}
	}

	return response.JSON{}
}

func projectDeploy(gp *server.Goploy, project model.Project, commitID string, branch string, serverIDs []int64, customVariables []model.ProjectScriptCustomVariable) (string, error) {
	bindProjectServers, err := model.ProjectServer{ProjectID: project.ID}.GetBindServerListByProjectID()

	if err != nil {
		return "", err
	}

	projectServers := bindProjectServers

	if len(serverIDs) > 0 {
		projectServers = model.ProjectServers{}
		for _, projectServer := range bindProjectServers {
			for _, serverID := range serverIDs {
				if projectServer.ServerID == serverID {
					projectServers = append(projectServers, projectServer)
				}
			}
		}
	}

	if len(customVariables) > 0 {
		project.Script.CustomVariables = customVariables
	} else {
		project.Script.CustomVariables = []model.ProjectScriptCustomVariable{}
	}

	project.PublisherID = gp.UserInfo.ID
	project.PublisherName = gp.UserInfo.Name
	project.DeployState = model.ProjectDeploying
	project.LastPublishToken = uuid.New().String()
	err = project.Publish()
	if err != nil {
		return "", err
	}
	deploy.AddTask(deploy.Gsync{
		UserInfo:       gp.UserInfo,
		Project:        project,
		ProjectServers: projectServers,
		CommitID:       commitID,
		Branch:         branch,
	})
	return project.LastPublishToken, nil
}

func projectReview(gp *server.Goploy, project model.Project, commitID string, branch string) error {
	if len(commitID) == 0 {
		return errors.New("commit id is required")
	}
	projectReviewModel := model.ProjectReview{
		ProjectID: project.ID,
		Branch:    branch,
		CommitID:  commitID,
		Creator:   gp.UserInfo.Name,
		CreatorID: gp.UserInfo.ID,
	}
	reviewURL := project.ReviewURL
	if len(reviewURL) > 0 {
		reviewURL = strings.Replace(reviewURL, "__PROJECT_ID__", strconv.FormatInt(project.ID, 10), 1)
		reviewURL = strings.Replace(reviewURL, "__PROJECT_NAME__", project.Name, 1)
		reviewURL = strings.Replace(reviewURL, "__BRANCH__", branch, 1)
		reviewURL = strings.Replace(reviewURL, "__ENVIRONMENT__", strconv.Itoa(int(project.Environment)), 1)
		reviewURL = strings.Replace(reviewURL, "__COMMIT_ID__", commitID, 1)
		reviewURL = strings.Replace(reviewURL, "__PUBLISH_TIME__", strconv.FormatInt(time.Now().Unix(), 10), 1)
		reviewURL = strings.Replace(reviewURL, "__PUBLISHER_ID__", gp.UserInfo.Name, 1)
		reviewURL = strings.Replace(reviewURL, "__PUBLISHER_NAME__", strconv.FormatInt(gp.UserInfo.ID, 10), 1)

		projectReviewModel.ReviewURL = reviewURL
	}
	id, err := projectReviewModel.AddRow()
	if err != nil {
		return err
	}
	if len(reviewURL) > 0 {
		callback := "http://"
		if gp.Request.TLS != nil {
			callback = "https://"
		}
		callback += gp.Request.Host + "/deploy/callback?project_review_id=" + strconv.FormatInt(id, 10)
		callback = url.QueryEscape(callback)
		reviewURL = strings.Replace(reviewURL, "__CALLBACK__", callback, 1)

		resp, err := http.Get(reviewURL)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
	}
	return nil
}
