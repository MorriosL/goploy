// Copyright 2026 The Goploy Authors. All rights reserved.
// Use of this source code is governed by a GPLv3-style
// license that can be found in the LICENSE file.

package deploy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/zhenorzz/goploy/internal/model"
	"github.com/zhenorzz/goploy/internal/pipeline/docker"
	"github.com/zhenorzz/goploy/internal/pkg"
	"github.com/zhenorzz/goploy/internal/repo"
	"gopkg.in/yaml.v3"
)

var simpleRef = regexp.MustCompile(`^[\pL\pN_./+@-]*$`)

func shellMode(mode string) bool {
	switch mode {
	case "", "sh", "bash", "zsh", "yaml":
		return true
	}
	return false
}

// Keep shell metacharacters out of both the template and YAML. Replace the
// reference on a copy and prepend the quoted assignment to each shell script
// only after the other substitutions, so a ref cannot expand other variables.
func bindRef(script, name string, value *string) string {
	if simpleRef.MatchString(*value) || !strings.Contains(script, "${"+name+"}") {
		return ""
	}
	name = "_GOPLOY_" + name
	assignment := name + "=" + pkg.QuoteShellPath("linux", *value) + "\n"
	*value = "${" + name + "}"
	return assignment
}

func bindCommitRefs(script string, info *repo.CommitInfo) string {
	return bindRef(script, "COMMIT_BRANCH", &info.Branch) + bindRef(script, "COMMIT_TAG", &info.Tag)
}

var shellQuotes = regexp.MustCompile(`\\.|"(?:\\.|[^"\\])*"|'[^']*'`)
var boundRef = regexp.MustCompile(`\${_GOPLOY_(?:PROJECT_BRANCH|COMMIT_BRANCH|COMMIT_TAG)\}`)

func withShellRefs(prefix, script string) string {
	if prefix == "" {
		return script
	}
	// Keep the literal parts of single-quoted words, e.g. 'tag=${COMMIT_TAG}'.
	return prefix + shellQuotes.ReplaceAllStringFunc(script, func(word string) string {
		if word[0] != '\'' {
			return word
		}
		return boundRef.ReplaceAllString(word, `'"$0"'`)
	})
}

// Only commands run in a shell. Restore bound refs in YAML data after parsing
// so punctuation in a tag cannot change the document structure.
func (gsync *Gsync) parsePipeline(content, prefix string) (docker.Script, error) {
	var pipeline docker.Script
	if err := yaml.Unmarshal([]byte(content), &pipeline); err != nil || prefix == "" {
		return pipeline, err
	}
	refs := strings.NewReplacer(
		"${_GOPLOY_COMMIT_BRANCH}", gsync.CommitInfo.Branch,
		"${_GOPLOY_COMMIT_TAG}", gsync.CommitInfo.Tag,
		"${_GOPLOY_PROJECT_BRANCH}", gsync.Project.Branch,
	)
	for i := range pipeline.Steps {
		step := &pipeline.Steps[i]
		step.Name = refs.Replace(step.Name)
		step.Image = refs.Replace(step.Image)
		options := &step.ImageOptions
		options.Registry = refs.Replace(options.Registry)
		options.Username = refs.Replace(options.Username)
		options.Password = refs.Replace(options.Password)
		options.Dockerfile = refs.Replace(options.Dockerfile)
	}
	return pipeline, nil
}

type AfterDeployScript struct {
	Name    string
	Content string
	Step    *docker.Step // Only set for YAML scripts.
}

// AfterDeployScripts renders the same per-server files for a publish and a
// rollback. Expand commit placeholders only in the original template, never
// inside a value supplied by the project, server or custom variables.
func (gsync *Gsync) AfterDeployScripts(server model.ProjectServer, serial int) ([]AfterDeployScript, error) {
	project := gsync.Project
	script := project.Script.AfterDeploy
	if script.Content == "" {
		return nil, nil
	}
	mode := script.Mode
	if mode == "" && server.Server.OS == model.ServerOSWindows {
		mode = "cmd"
	}
	info := gsync.CommitInfo
	if !simpleRef.MatchString(info.Commit) && (strings.Contains(script.Content, "${COMMIT_ID}") || strings.Contains(script.Content, "${COMMIT_SHORT_ID}")) {
		return nil, fmt.Errorf("invalid commit ID for after deploy script")
	}
	prefix := bindCommitRefs(script.Content, &info)
	content := info.ReplaceDeployVars(script.Content, project.Script.CustomVariables...)
	if prefix != "" && !boundRef.MatchString(content) {
		prefix = ""
	}
	if shellMode(mode) {
		prefix += bindRef(content, "PROJECT_BRANCH", &project.Branch)
	} else if prefix != "" {
		return nil, fmt.Errorf("cannot safely substitute commit ref in %s mode", mode)
	}
	content = project.ReplaceVars(content)
	content = project.ReplaceCustomVars(content)
	content = server.ReplaceVars(content)
	content = strings.ReplaceAll(content, "${SERVER_TOTAL_NUMBER}", strconv.Itoa(len(gsync.ProjectServers)))
	content = strings.ReplaceAll(content, "${SERVER_SERIAL_NUMBER}", strconv.Itoa(serial))

	base := fmt.Sprintf("goploy-after-deploy-p%d-s%d", project.ID, server.ServerID)
	if script.Mode != "yaml" {
		return []AfterDeployScript{{Name: base + "." + pkg.GetScriptExt(script.Mode), Content: withShellRefs(prefix, content)}}, nil
	}

	pipeline, err := gsync.parsePipeline(content, prefix)
	if err != nil {
		return nil, fmt.Errorf("parse after deploy script: %w", err)
	}
	files := make([]AfterDeployScript, 0, len(pipeline.Steps))
	for i := range pipeline.Steps {
		step := &pipeline.Steps[i]
		step.ScriptName = fmt.Sprintf("%s-y%d", base, i)
		files = append(files, AfterDeployScript{
			Name:    step.ScriptName,
			Content: withShellRefs(prefix, strings.Join(step.Commands, "\n")),
			Step:    step,
		})
	}
	return files, nil
}
