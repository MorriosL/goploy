package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	log "github.com/sirupsen/logrus"
	"github.com/zhenorzz/goploy/cmd/server/ws"
	"github.com/zhenorzz/goploy/config"
	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/pipeline/docker"
	"github.com/zhenorzz/goploy/internal/pkg/cmd"
	"github.com/zhenorzz/goploy/internal/transmitter"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (gsync *Gsync) serverStage() error {
	ws.Send(ws.Data{
		Type:    ws.TypeProject,
		Message: deployMessage{ProjectID: gsync.Project.ID, ProjectName: gsync.Project.Name, State: Deploying, Message: "Sync"},
	})
	ch := make(chan syncMessage, len(gsync.ProjectServers))
	gsync.PublishTrace.Type = model.Deploy
	var serverSync = func(projectServer model.ProjectServer, index int) {
		project := gsync.Project
		publishTraceModel := gsync.PublishTrace
		publishTraceModel.InsertTime = time.Now().Format("20060102150405")
		scripts, err := gsync.AfterDeployScripts(projectServer, index)
		if err == nil {
			project.Script.AfterDeploy.ScriptNames = nil
			for _, script := range scripts {
				content := script.Content
				if script.Step != nil {
					content += "\nrm -f " + docker.GetDockerProjectScriptPath(project.ID, script.Name)
				}
				if err = os.WriteFile(filepath.Join(config.GetProjectPath(project.ID), script.Name), []byte(content), 0755); err != nil {
					break
				}
				project.Script.AfterDeploy.ScriptNames = append(project.Script.AfterDeploy.ScriptNames, script.Name)
			}
		}
		if err != nil {
			publishTraceModel.Detail = err.Error()
			publishTraceModel.State = model.Fail
			if _, err := publishTraceModel.AddRow(); err != nil {
				log.Errorf(projectLogFormat, project.ID, err)
			}
			ch <- syncMessage{serverName: projectServer.Server.Name, projectID: project.ID, detail: err.Error(), state: model.ProjectFail}
			return
		}

		transmitterEntity := transmitter.New(project, projectServer)
		logCmd := transmitterEntity.String()
		log.Trace("projectID: " + strconv.FormatInt(project.ID, 10) + " " + logCmd)
		ext, _ := json.Marshal(struct {
			ServerID   int64  `json:"serverId"`
			ServerName string `json:"serverName"`
			Command    string `json:"command"`
		}{projectServer.ServerID, projectServer.Server.Name, logCmd})
		publishTraceModel.Ext = string(ext)

		if transmitterOutput, err := transmitterEntity.Exec(); err != nil {
			log.Error(fmt.Sprintf("projectID: %d transmit exec err: %s, output: %s", project.ID, err, transmitterOutput))
			publishTraceModel.Detail = fmt.Sprintf("err: %s\noutput: %s", err, transmitterOutput)
			publishTraceModel.State = model.Fail
			if _, err := publishTraceModel.AddRow(); err != nil {
				log.Errorf(projectLogFormat, project.ID, err)
			}

			ch <- syncMessage{
				serverName: projectServer.Server.Name,
				projectID:  project.ID,
				detail:     err.Error(),
				state:      model.ProjectFail,
			}
			return
		} else {
			publishTraceModel.Detail = transmitterOutput
			publishTraceModel.State = model.Success
			if _, err := publishTraceModel.AddRow(); err != nil {
				log.Errorf(projectLogFormat, project.ID, err)
			}
		}

		runYAML := len(scripts) > 0 && scripts[0].Step != nil
		// Switch the symlink before Docker mounts project.Path as well.
		if !runYAML || project.SymlinkPath != "" {
			var afterDeployCommands []string
			cmdEntity := cmd.New(projectServer.Server.OS)
			if len(project.SymlinkPath) != 0 {
				destDir := cmd.Join(project.SymlinkPath, project.LastPublishToken)
				afterDeployCommands = append(afterDeployCommands, cmdEntity.Symlink(destDir, project.Path))
			}

			var scriptContent string
			if !runYAML && len(scripts) > 0 {
				scriptContent = scripts[0].Content
				afterDeployScriptPath := cmd.Join(project.Path, scripts[0].Name)
				afterDeployCommands = append(afterDeployCommands, cmdEntity.Script(project.Script.AfterDeploy.Mode, afterDeployScriptPath))
				afterDeployCommands = append(afterDeployCommands, cmdEntity.Remove(afterDeployScriptPath))
			}

			// no symlink and deploy script
			if len(afterDeployCommands) == 0 {
				ch <- syncMessage{
					serverName: projectServer.Server.Name,
					projectID:  project.ID,
					state:      model.ProjectSuccess,
				}
				return
			}
			completeAfterDeployCmd := strings.Join(afterDeployCommands, "&&")
			publishTraceModel.Type = model.AfterDeploy
			publishTraceModel.InsertTime = time.Now().Format("20060102150405")
			ext, _ = json.Marshal(struct {
				ServerID   int64  `json:"serverId"`
				ServerName string `json:"serverName"`
				Script     string `json:"script"`
			}{projectServer.ServerID, projectServer.Server.Name, scriptContent})
			publishTraceModel.Ext = string(ext)

			client, err := projectServer.ToSSHConfig().Dial()
			if err != nil {
				log.Error(err.Error())
				publishTraceModel.Detail = err.Error()
				publishTraceModel.State = model.Fail
				if _, err := publishTraceModel.AddRow(); err != nil {
					log.Errorf(projectLogFormat, project.ID, err)
				}
				ch <- syncMessage{
					serverName: projectServer.Server.Name,
					projectID:  project.ID,
					detail:     err.Error(),
					state:      model.ProjectFail,
				}
				return
			}
			defer client.Close()

			session, sessionErr := client.NewSession()
			if sessionErr != nil {
				log.Error(sessionErr.Error())
				publishTraceModel.Detail = sessionErr.Error()
				publishTraceModel.State = model.Fail
				if _, err := publishTraceModel.AddRow(); err != nil {
					log.Errorf(projectLogFormat, project.ID, err)
				}
				ch <- syncMessage{
					serverName: projectServer.Server.Name,
					projectID:  project.ID,
					detail:     sessionErr.Error(),
					state:      model.ProjectFail,
				}
				return
			}
			defer session.Close()

			log.Trace(fmt.Sprintf("projectID: %d ssh exec: %s", project.ID, completeAfterDeployCmd))

			output, err := session.CombinedOutput(completeAfterDeployCmd)
			if err != nil {
				log.Error(fmt.Sprintf("projectID: %d ssh exec err: %s, output: %s", project.ID, err, output))
				publishTraceModel.Detail = fmt.Sprintf("err: %s\noutput: %s", err, output)
				publishTraceModel.State = model.Fail
				if _, err := publishTraceModel.AddRow(); err != nil {
					log.Errorf(projectLogFormat, project.ID, err)
				}
				ch <- syncMessage{
					serverName: projectServer.Server.Name,
					projectID:  project.ID,
					detail:     fmt.Sprintf("%s\noutput: %s", err.Error(), output),
					state:      model.ProjectFail,
				}
				return
			}

			publishTraceModel.Detail = string(output)
			publishTraceModel.State = model.Success
			if _, err := publishTraceModel.AddRow(); err != nil {
				log.Error("projectID: " + strconv.FormatInt(project.ID, 10) + " " + err.Error())
			}
		}

		if runYAML {
			dockerConfig := docker.Config{
				ProjectID:   project.ID,
				ProjectPath: project.Path,
				Server:      projectServer.Server,
			}

			if err := dockerConfig.Setup(); err != nil {
				log.Error(fmt.Sprintf("projectID: %d err: %s", project.ID, err))
				publishTraceModel.Detail = err.Error()
				publishTraceModel.State = model.Fail
				if _, err := publishTraceModel.AddRow(); err != nil {
					log.Errorf(projectLogFormat, project.ID, err)
				}
				ch <- syncMessage{
					serverName: projectServer.Server.Name,
					projectID:  project.ID,
					detail:     err.Error(),
					state:      model.ProjectFail,
				}
				return
			}

			for _, script := range scripts {
				publishTraceModel.Type = model.AfterDeploy
				publishTraceModel.InsertTime = time.Now().Format("20060102150405")

				step := *script.Step
				dockerOutput, dockerErr := dockerConfig.Run(step)

				ext, _ = json.Marshal(struct {
					ServerID   int64  `json:"serverId"`
					ServerName string `json:"serverName"`
					Script     string `json:"script"`
					Step       string `json:"step"`
				}{projectServer.ServerID, projectServer.Server.Name, script.Content, step.Name})
				publishTraceModel.Ext = string(ext)

				scriptFullName := filepath.Join(config.GetProjectPath(project.ID), step.ScriptName)
				_ = os.Remove(scriptFullName)

				if dockerErr != nil {
					log.Error(fmt.Sprintf("projectID: %d run docker script err: %s", project.ID, dockerErr))
					publishTraceModel.Detail = fmt.Sprintf("err: %s\noutput: %s", dockerErr, dockerOutput)
					publishTraceModel.State = model.Fail
					if _, err := publishTraceModel.AddRow(); err != nil {
						log.Errorf(projectLogFormat, project.ID, err)
					}
					ch <- syncMessage{
						serverName: projectServer.Server.Name,
						projectID:  project.ID,
						detail:     fmt.Sprintf("err: %s\noutput: %s", dockerErr, dockerOutput),
						state:      model.ProjectFail,
					}
					return
				} else {
					publishTraceModel.Detail = dockerOutput
					publishTraceModel.State = model.Success
					if _, err := publishTraceModel.AddRow(); err != nil {
						log.Error("projectID: " + strconv.FormatInt(project.ID, 10) + " " + err.Error())
					}
				}
			}
		}

		ch <- syncMessage{
			serverName: projectServer.Server.Name,
			projectID:  project.ID,
			state:      model.ProjectSuccess,
		}
	}

	for index, projectServer := range gsync.ProjectServers {
		if gsync.Project.DeployServerMode == "serial" {
			serverSync(projectServer, index+1)
		} else {
			go serverSync(projectServer, 0)
		}
	}

	message := ""
	for i := 0; i < len(gsync.ProjectServers); i++ {
		msg := <-ch
		if msg.state == model.ProjectFail {
			message += msg.serverName + " error message: " + msg.detail + ", "
		}
	}
	message = strings.TrimRight(message, ", ")
	close(ch)

	if message != "" {
		return errors.New(message)
	}
	return nil
}
