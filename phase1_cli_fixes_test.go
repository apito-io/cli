package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBackupAndRestoreHiddenFromRootHelp(t *testing.T) {
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	if err := rootCmd.Help(); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, hidden := range []string{"\n  backup ", "\n  restore "} {
		if strings.Contains(help, hidden) {
			t.Fatalf("root help must hide %q:\n%s", strings.TrimSpace(hidden), help)
		}
	}
}

func TestKeyProjectCreateDefaultRoleAndDuration(t *testing.T) {
	var gotVars map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/system/cli/v1/capabilities":
			_, _ = w.Write([]byte(`{"capabilities":{"project_access":true,"project_tokens":true}}`))
		case "/system/graphql":
			var body struct {
				Variables map[string]interface{} `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotVars = body.Variables
			_, _ = w.Write([]byte(`{"data":{"generateProjectToken":{"token":"ak_test"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APITO_CREDENTIAL_STORE", "file")
	acc := AccountConfig{ServerURL: srv.URL}
	acc.SetToken("apt_lab")
	if err := saveCLIConfig(&CLIConfig{DefaultAccount: "lab", Accounts: map[string]AccountConfig{"lab": acc}}); err != nil {
		t.Fatal(err)
	}
	flagAccount = "lab"
	flagProject = "proj-1"
	keyName = "default-key"
	keyRole = ""
	keyDuration = ""
	t.Cleanup(func() {
		flagAccount, flagProject, keyName, keyRole, keyDuration = "", "", "", "", ""
	})
	if err := keyProjectCreateCmd.RunE(keyProjectCreateCmd, nil); err != nil {
		t.Fatal(err)
	}
	if gotVars["role"] != "api" {
		t.Fatalf("default role = %v, want api", gotVars["role"])
	}
	if gotVars["duration"] != "8760h" {
		t.Fatalf("default duration = %v, want 8760h", gotVars["duration"])
	}
}

func TestSchemaSyncDryRunWithoutTTYExitsZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.Contains(body.Query, "schemaVersioningStatus"):
			_, _ = w.Write([]byte(`{"data":{"schemaVersioningStatus":{"enabled":false,"has_draft":false}}}`))
		case strings.Contains(body.Query, "schemaPreview"):
			_, _ = w.Write([]byte(`{"data":{"schemaPreview":"{\"models\":[{\"name\":\"note\",\"fields\":[{\"identifier\":\"old_only\",\"label\":\"Old\",\"field_type\":\"text\",\"input_type\":\"string\"}]}]}"}}`))
		case strings.Contains(body.Query, "projectModelsInfo"):
			_, _ = w.Write([]byte(`{"data":{"projectModelsInfo":[{"name":"note","fields":[{"identifier":"old_only","label":"Old","field_type":"text","input_type":"string"}]}]}}`))
		default:
			t.Fatalf("unexpected write or query during dry-run: %s", body.Query)
		}
	}))
	defer srv.Close()

	toClient := newSyncGraphQLClient(srv.URL, "apt_test", 10).WithProject("proj-1")
	sourceModels := []SyncModel{{
		Name: "note",
		Fields: []SyncField{{
			Identifier: "title",
			Label:      "Title",
			FieldType:  "text",
			InputType:  "string",
		}},
	}}
	endpoints := SyncEndpoints{
		FromAccount: "filesystem",
		ToAccount:   "local",
		FromURL:     "filesystem:/tmp/bp",
		ToURL:       srv.URL,
		FromProject: SyncProject{ID: "filesystem", Name: "filesystem"},
		ToProject:   SyncProject{ID: "proj-1", Name: "proj-1"},
	}
	if err := runSchemaSyncFromModels(sourceModels, toClient, endpoints, true, false, false); err != nil {
		t.Fatalf("dry-run without TTY failed: %v", err)
	}
}
