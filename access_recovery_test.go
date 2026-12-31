package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// fakeAccessServer is an engine with two tokens: apt_old (cli_sync, no
// tenants.read) and apt_new, which the device login hands out.
type fakeAccessServer struct {
	*httptest.Server
	mu     sync.Mutex
	caps   map[string][]string
	starts int
}

func newFakeAccessServer(t *testing.T) *fakeAccessServer {
	f := &fakeAccessServer{caps: map[string][]string{
		"apt_old": {"projects.read", "schema.read", "sync.read"},
		"apt_new": {"projects.read", "schema.read", "sync.read", "tenants.read"},
	}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		caps := f.caps[token]
		f.mu.Unlock()
		switch r.URL.Path {
		case "/system/access-tokens/me":
			if caps == nil {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"bad token"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"token": map[string]interface{}{
				"name": "CLI " + token, "preset": "cli_sync", "project_grant_mode": "all_admin_projects",
				"tenant_grant_mode": "all", "capabilities": caps,
			}})
		case "/system/graphql":
			if !containsString(caps, "tenants.read") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"CAPABILITY_DENIED: missing capability tenants.read","code":403}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"searchTenantsByDomain":{"tenant":{"id":"T1","name":"Demo","domain":"demo"}}}}`))
		case "/system/cli/v1/login/start":
			f.mu.Lock()
			f.starts++
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"device_code":"dev","user_code":"ABCD","verification_uri":"http://verify","interval":1,"expires_in":60}`))
		case "/system/cli/v1/login/poll":
			_, _ = w.Write([]byte(`{"status":"approved","access_token":"apt_new"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// setupAccessRecovery stores udb-local (apt_old) and a second default account,
// and stubs the prompt and the browser.
func setupAccessRecovery(t *testing.T, srv *fakeAccessServer, choices ...string) *string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APITO_CREDENTIAL_STORE", "file")
	if err := saveNamedAccount("udb-local", srv.URL, "apt_old", "custom", "http://console.test"); err != nil {
		t.Fatal(err)
	}
	if err := saveNamedAccount("udbhabon", "https://example.invalid", "apt_prod", "custom", ""); err != nil {
		t.Fatal(err)
	}
	opened := new(string)
	i := 0
	accessRecoveryInteractive = func() bool { return true }
	accessRecoveryChoice = func(accessGap, []string) string {
		if i >= len(choices) {
			return choiceExit
		}
		c := choices[i]
		i++
		return c
	}
	loginOpen = func(page string) error { *opened = page; return nil }
	t.Cleanup(func() {
		accessRecoveryInteractive = stdinIsTerminal
		accessRecoveryChoice = promptAccessRecoveryChoice
		loginOpen = openBrowser
		dumpYes = false
	})
	return opened
}

func TestMissingCapabilityFromError(t *testing.T) {
	cases := map[string]string{
		`TO tenant lookup by domain "demo": HTTP 403: {"message":"CAPABILITY_DENIED: missing capability tenants.read","code":403}`: "tenants.read",
		"graphql errors: CAPABILITY_DENIED: missing capability schema.publish":                                                     "schema.publish",
		"HTTP 403: Super admin access required":                                                                                    "",
	}
	for msg, want := range cases {
		if got := missingCapabilityFromError(errors.New(msg)); got != want {
			t.Errorf("%q → %q, want %q", msg, got, want)
		}
	}
	if missingCapabilityFromError(nil) != "" {
		t.Error("nil error")
	}
}

func TestDeviceAccessScopeKeepsGrantsAndAddsMissing(t *testing.T) {
	info := &accessTokenInfo{
		Capabilities:     []string{"sync.read", "projects.read"},
		ProjectGrantMode: "selected",
		ProjectIDs:       []string{"p1"},
		TenantGrantMode:  "selected",
	}
	s := newDeviceAccessScope(info, []string{"tenants.read"}, "p2", "apito migrate")
	page := s.applyTo("http://localhost:4000/cli?device_code=dev&user_code=ABCD")
	u, err := url.Parse(page)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	want := map[string]string{
		"device_code":        "dev",
		"user_code":          "ABCD",
		"preset":             "custom",
		"capabilities":       "projects.read,sync.read,tenants.read",
		"missing":            "tenants.read",
		"project_grant_mode": "selected",
		"project_ids":        "p1,p2",
		// Selected tenants cannot be carried in a URL; fall back to all.
		"tenant_grant_mode": "all",
		"reason":            "apito migrate",
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
	var nilScope *deviceAccessScope
	if nilScope.applyTo("http://x/cli?a=1") != "http://x/cli?a=1" {
		t.Error("nil scope changed the page")
	}
}

func TestEnsureAccountAccessGrantsInBrowserAndRechecks(t *testing.T) {
	srv := newFakeAccessServer(t)
	opened := setupAccessRecovery(t, srv, choiceGrant)
	client := newSystemClient(srv.URL, "apt_old", 5)
	gap := accessGap{Side: "TO", Account: "udb-local", ProjectID: "arot_vv87i", Reason: "apito migrate", Need: []string{"projects.read", "tenants.read"}}

	if err := ensureAccountAccess(client, gap); err != nil {
		t.Fatal(err)
	}
	if client.token != "apt_new" {
		t.Fatalf("client token = %s", client.token)
	}
	if !strings.HasPrefix(*opened, "http://console.test/cli?") {
		t.Fatalf("opened %s, want the account's console", *opened)
	}
	if !strings.Contains(*opened, "missing=tenants.read") || !strings.Contains(*opened, "tenants.read") || !strings.Contains(*opened, "preset=custom") {
		t.Fatalf("opened %s", *opened)
	}
	cfg, err := loadCLIConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Accounts["udb-local"].Token() != "apt_new" {
		t.Fatalf("stored token = %s", cfg.Accounts["udb-local"].Token())
	}
	if cfg.DefaultAccount != "udbhabon" || cfg.Accounts["udb-local"].Kind != "custom" || cfg.Accounts["udb-local"].ServerURL != srv.URL {
		t.Fatalf("account changed: default=%s acc=%+v", cfg.DefaultAccount, cfg.Accounts["udb-local"])
	}
}

func TestEnsureAccountAccessPassesWhenTokenHasAccess(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv)
	accessRecoveryChoice = func(accessGap, []string) string { t.Fatal("prompted"); return choiceExit }
	client := newSystemClient(srv.URL, "apt_new", 5)
	if err := ensureAccountAccess(client, accessGap{Account: "udb-local", Need: []string{"tenants.read"}}); err != nil {
		t.Fatal(err)
	}
	if srv.starts != 0 {
		t.Fatal("started a browser login")
	}
}

func TestWithAccessRecoveryRetriesLookupAfterGrant(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv, choiceGrant)
	client := newSyncGraphQLClient(srv.URL, "apt_old", 5).WithProject("arot_vv87i")
	gap := accessGap{Side: "TO", Account: "udb-local", ProjectID: "arot_vv87i", Reason: "apito migrate", Need: []string{"projects.read"}}

	var got *SyncTenant
	err := withAccessRecovery(&client.SystemClient, gap, func() (lerr error) {
		got, lerr = lookupDumpTenant(client, "arot_vv87i", "demo", "TO")
		return lerr
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "T1" {
		t.Fatalf("tenant = %+v", got)
	}
}

func TestAccessRecoveryCheckAgainPicksUpTokenFromAnotherLogin(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv, choiceCheck)
	// Another terminal ran apito login and stored a token with the access.
	if err := replaceAccountToken("udb-local", "apt_new"); err != nil {
		t.Fatal(err)
	}
	client := newSystemClient(srv.URL, "apt_old", 5)
	if err := ensureAccountAccess(client, accessGap{Side: "TO", Account: "udb-local", Need: []string{"tenants.read"}}); err != nil {
		t.Fatal(err)
	}
	if client.token != "apt_new" || srv.starts != 0 {
		t.Fatalf("token=%s starts=%d", client.token, srv.starts)
	}
}

func TestAccessRecoveryExitKeepsOriginalError(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv, choiceExit)
	client := newSyncGraphQLClient(srv.URL, "apt_old", 5).WithProject("p")
	err := withAccessRecovery(&client.SystemClient, accessGap{Side: "TO", Account: "udb-local"}, func() error {
		_, lerr := lookupDumpTenant(client, "p", "demo", "TO")
		return lerr
	})
	if err == nil || !strings.Contains(err.Error(), "CAPABILITY_DENIED") {
		t.Fatalf("err = %v", err)
	}
}

func TestAccessRecoveryWithoutTerminalExplains(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv)
	accessRecoveryInteractive = func() bool { return false }
	client := newSystemClient(srv.URL, "apt_old", 5)
	err := ensureAccountAccess(client, accessGap{Side: "TO", Account: "udb-local", Need: []string{"tenants.read"}})
	if err == nil || !strings.Contains(err.Error(), "missing tenants.read") || !strings.Contains(err.Error(), "apito login udb-local") {
		t.Fatalf("err = %v", err)
	}
}

func TestAccessRecoveryGrantProblemIsNotACapability(t *testing.T) {
	srv := newFakeAccessServer(t)
	setupAccessRecovery(t, srv)
	accessRecoveryChoice = func(accessGap, []string) string { t.Fatal("prompted"); return choiceExit }
	client := newSystemClient(srv.URL, "apt_new", 5)
	denied := fmt.Errorf("HTTP 403: %s", `{"message":"CAPABILITY_DENIED: missing capability tenants.read"}`)
	err := recoverFromCapabilityDenied(client, accessGap{Side: "TO", Account: "udb-local", ProjectID: "p9"}, denied)
	if err == nil || !strings.Contains(err.Error(), "project grant") {
		t.Fatalf("err = %v", err)
	}
}

func TestDumpRequiredCapabilities(t *testing.T) {
	if got := dumpRequiredCapabilities("saas-per-tenant"); strings.Join(got, ",") != "projects.read,tenants.read" {
		t.Fatalf("per-tenant = %v", got)
	}
	if got := dumpRequiredCapabilities("general"); strings.Join(got, ",") != "projects.read" {
		t.Fatalf("general = %v", got)
	}
}
