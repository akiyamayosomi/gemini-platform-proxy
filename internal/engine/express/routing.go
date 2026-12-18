package express

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type Target struct{ Model, Action, Path, Version, ProjectID, Location string }

var ErrProjectRequired = errors.New("express: set the Google project ID to explicitly use locations/global")

var (
	locationPattern         = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	projectIDPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	numericProjectIDPattern = regexp.MustCompile(`^[0-9]+$`)
	errorProjectPattern     = regexp.MustCompile(`projects/([A-Za-z0-9][A-Za-z0-9._:-]*)(?:/|["\s]|$)`)
	fullTargetPattern       = regexp.MustCompile(`^(v1|v1beta1)/projects/([A-Za-z0-9][A-Za-z0-9._:-]*)/locations/([^/]+)/publishers/google/models/([A-Za-z0-9_.@-]+):(generateContent|streamGenerateContent|countTokens)$`)
	shortTargetPattern      = regexp.MustCompile(`^(v1|v1beta1)/publishers/google/models/([A-Za-z0-9_.@-]+):(generateContent|streamGenerateContent|countTokens)$`)
	aliasTargetPattern      = regexp.MustCompile(`^(v1|v1beta|v1beta1|v1alpha)/models/([A-Za-z0-9_.@-]+):(generateContent|streamGenerateContent|countTokens)$`)
)

func ValidLocation(location string) bool {
	return locationPattern.MatchString(location)
}

func ValidProjectID(project string) bool {
	return projectIDPattern.MatchString(project)
}

// ResolveTarget 解析 Vertex 模型端点路径；传入 project 时将简写路径展开为 global 区域完整资源路径。
func ResolveTarget(path, project string) (Target, error) {
	if full := fullTargetPattern.FindStringSubmatch(path); full != nil {
		if !ValidLocation(full[3]) {
			return Target{}, errors.New("express: invalid location")
		}
		return Target{Model: full[4], Action: full[5], Path: "/" + path, Version: full[1], ProjectID: full[2], Location: full[3]}, nil
	}
	short := shortTargetPattern.FindStringSubmatch(path)
	if short == nil {
		if alias := aliasTargetPattern.FindStringSubmatch(path); alias != nil {
			short = alias
			if short[1] == "v1beta" || short[1] == "v1alpha" {
				short[1] = "v1"
			}
		}
	}
	if short == nil {
		return Target{}, errors.New("express: unknown model endpoint")
	}
	target := Target{Model: short[2], Action: short[3], Version: short[1], Path: "/" + short[1] + "/publishers/google/models/" + short[2] + ":" + short[3]}
	project = strings.TrimSpace(project)
	if project == "" {
		return target, nil
	}
	if !ValidProjectID(project) {
		return target, ErrProjectRequired
	}
	target.Path = "/" + short[1] + "/projects/" + project + "/locations/global/publishers/google/models/" + target.Model + ":" + target.Action
	target.ProjectID = project
	target.Location = "global"
	return target, nil
}

func resolveRouting(path, after404 string) (Target, error) {
	target, err := ResolveTarget(path, "")
	if err != nil {
		return target, err
	}
	if after404 != "" {
		target.ProjectID = after404
		target.Location = "global"
		target.Path = "/" + target.Version + "/projects/" + after404 + "/locations/global/publishers/google/models/" + target.Model + ":" + target.Action
		return target, nil
	}
	if target.ProjectID != "" && target.Location != "" && target.Location != "global" {
		if spec, _ := config.ResolveModelSpec(target.Model); spec.GlobalEndpointOnly {
			target.Location = "global"
			target.Path = "/" + target.Version + "/projects/" + target.ProjectID + "/locations/global/publishers/google/models/" + target.Model + ":" + target.Action
		}
	}
	return target, nil
}

// ExtractProjectID 从 Google 结构化错误响应中提取项目 ID（同时出现名称与数字编号时优先返回数字编号）。
func ExtractProjectID(body []byte) string {
	var value struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &value) != nil || len(value.Error) == 0 || string(value.Error) == "null" {
		return ""
	}
	var errorObject struct {
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(value.Error, &errorObject) != nil {
		return ""
	}
	text := errorObject.Message + " " + string(errorObject.Details)
	matches := errorProjectPattern.FindAllStringSubmatch(text, -1)
	chosen := ""
	for _, match := range matches {
		id := match[1]
		if !ValidProjectID(id) {
			continue
		}
		if chosen == "" {
			chosen = id
		}
		if numericProjectIDPattern.MatchString(id) {
			return id
		}
	}
	return chosen
}
