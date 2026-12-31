package main

import (
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const (
	pluginID = "qoder"
	version  = "0.1.64"
	author   = "mcheiyue"
	repoURL  = "https://github.com/mcheiyue/qoder-cpa"
)

func registration() map[string]any {
	return map[string]any{
		"schema_version": pluginabi.SchemaVersion,
		"metadata": map[string]any{
			"Name":             pluginID,
			"Version":          version,
			"Author":           author,
			"GitHubRepository": repoURL,
			"ConfigFields": []pluginapi.ConfigField{{
				Name: paidContinueConfigKey, Type: pluginapi.ConfigFieldTypeBoolean, Default: false,
				Description: "retry Qoder 145/146 once with Cosy-Paid-Confirmed=true",
			}},
		},
		"capabilities": map[string]any{
			"auth_provider":           true,
			"model_provider":          true,
			"executor":                true,
			"management_api":          true,
			"scheduler":               true,
			"quota_provider":          true,
			"executor_model_scope":    "oauth",
			"executor_input_formats":  []string{"chat-completions"},
			"executor_output_formats": []string{"chat-completions"},
		},
	}
}
